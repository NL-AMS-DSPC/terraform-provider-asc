package client

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/nl-ams-dspc/terraform-provider-asc/internal/asc/infra"
)

const (
	volumeKind = "volume"
	// These statuses mean the requested volume change has not settled.
	statusVolumeCreating = "pending"
	statusVolumeResizing = "resizing"
)

// Volume is keyed by name; the gateway carries its UUID in the URN.
type Volume struct {
	URN          string
	Name         string
	SizeGiB      int64
	Status       string
	LastError    string
	TenantID     string
	AttachedToVM string
	Tags         []Tag
	Labels       map[string]string
	Annotations  map[string]string
}

// CreateVolumeRequest describes a volume to create with POST /volumes.
type CreateVolumeRequest struct {
	Name    string
	SizeGiB int64 `json:"size_gib"`
	Tags    []Tag
}

func (v Volume) lifecycle() (string, string) { return v.Status, v.LastError }

func (v Volume) tags() []Tag { return v.Tags }

// CreateVolume waits for provisioning. Duplicate names return an untyped 500, which cannot
// safely be retried because the create may have partially succeeded.
func (c *Runtime) CreateVolume(ctx context.Context, request CreateVolumeRequest) (Volume, error) {
	if err := ValidateVolumeSize(request.SizeGiB); err != nil {
		return Volume{}, err
	}
	operationCtx, cancel := context.WithTimeout(ctx, c.lifecycleTimeout)
	defer cancel()

	body := infra.CreateVolumeJSONRequestBody{
		Name:    request.Name,
		SizeGib: int(request.SizeGiB),
	}
	err := callInfra[infra.CreateVolumeResponse](operationCtx, func(ctx context.Context) (*http.Response, error) {
		return c.infraAPI().CreateVolume(ctx, &infra.CreateVolumeParams{XTenant: c.tenant()}, body, c.infraEditor())
	}, nil)
	if err != nil {
		return Volume{}, err
	}
	created, err := waitUntil(operationCtx, c, volumeKind, request.Name, c.volumeReader(request.Name), func(current Volume) bool {
		return !strings.EqualFold(current.Status, statusDeleting) && !strings.EqualFold(current.Status, statusVolumeCreating)
	}, "finish provisioning")
	if err != nil || len(request.Tags) == 0 {
		return created, err
	}
	return c.UpdateVolumeTags(operationCtx, request.Name, nil, request.Tags)
}

// GetVolume reads one volume by name.
func (c *Runtime) GetVolume(ctx context.Context, name string) (Volume, error) {
	var wire infra.VolumeResponse
	err := callInfra(ctx, func(ctx context.Context) (*http.Response, error) {
		if err := checkSegments(name); err != nil {
			return nil, err
		}
		return c.infraAPI().GetVolume(ctx, name, &infra.GetVolumeParams{XTenant: c.tenant()}, c.infraEditor())
	}, &wire)
	if err != nil {
		return Volume{}, err
	}
	return Volume{
		URN:          value(wire.Urn),
		Name:         value(wire.Name),
		SizeGiB:      int64(value(wire.SizeGib)),
		Status:       enumString(wire.Status),
		LastError:    value(wire.LastError),
		TenantID:     value(wire.TenantID),
		AttachedToVM: value(wire.AttachedToVM),
		Tags:         tagsFromInfra(wire.Tags),
		Labels:       stringMap(wire.Labels),
		Annotations:  stringMap(wire.Annotations),
	}, nil
}

// The gateway clears its resize latch after success or failure.
func (c *Runtime) ResizeVolume(ctx context.Context, name string, size int64) (Volume, error) {
	err := ValidateVolumeSize(size)
	if err != nil {
		return Volume{}, fmt.Errorf("resize volume %q: %w", name, err)
	}

	operationCtx, cancel := context.WithTimeout(ctx, c.lifecycleTimeout)
	defer cancel()

	err = callInfra[infra.ResizeVolumeResponse](operationCtx, func(ctx context.Context) (*http.Response, error) {
		if err := checkSegments(name); err != nil {
			return nil, err
		}
		return c.infraAPI().ResizeVolume(ctx, name, &infra.ResizeVolumeParams{XTenant: c.tenant()},
			infra.ResizeVolumeJSONRequestBody{SizeGib: int(size)}, c.infraEditor())
	}, nil)
	if err != nil {
		return Volume{}, fmt.Errorf("resize volume %q: %w", name, err)
	}
	return waitUntil(operationCtx, c, volumeKind, name, c.volumeReader(name), func(current Volume) bool {
		if strings.EqualFold(current.Status, statusVolumeResizing) {
			return false
		}
		return current.SizeGiB == size
	}, "report its new size")
}

// UpdateVolumeTags patches and reads back tags. The gateway reports a tag-limit violation
// as an untyped 500.
func (c *Runtime) UpdateVolumeTags(ctx context.Context, name string, current, desired []Tag) (Volume, error) {
	patch := func(ctx context.Context, body infra.PatchTagsRequest) error {
		return callInfra[infra.VolumeResponse](ctx, func(ctx context.Context) (*http.Response, error) {
			if err := checkSegments(name); err != nil {
				return nil, err
			}
			return c.infraAPI().PatchVolume(ctx, name, &infra.PatchVolumeParams{XTenant: c.tenant()}, body, c.infraEditor())
		}, nil)
	}
	return reconcileTags(ctx, c, volumeKind, name, patch, current, desired, c.volumeReader(name))
}

// DeleteVolume waits for deletion. Attached volumes return ErrResourceConflict and must be
// detached separately.
func (c *Runtime) DeleteVolume(ctx context.Context, name string) error {
	return deleteAndWait(ctx, c, volumeKind, name, func(ctx context.Context) error {
		return callInfra[infra.DeleteVolumeResponse](ctx, func(ctx context.Context) (*http.Response, error) {
			if err := checkSegments(name); err != nil {
				return nil, err
			}
			return c.infraAPI().DeleteVolume(ctx, name, &infra.DeleteVolumeParams{XTenant: c.tenant()}, c.infraEditor())
		}, nil)
	}, c.volumeReader(name))
}

func (c *Runtime) volumeReader(name string) readFunc[Volume] {
	return func(ctx context.Context) (Volume, error) { return c.GetVolume(ctx, name) }
}

func ValidateVolumeSize(size int64) error {
	if size < 1 || size > 3000 {
		return fmt.Errorf("size_gib must be between 1 and 3000")
	}
	return nil
}
