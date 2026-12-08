package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nl-ams-dspc/terraform-provider-asc/internal/asc/infra"
)

func TestCreateVolumeWaitsUntilProvisioningSettles(t *testing.T) {
	t.Parallel()
	var posts, gets atomic.Int64
	var body infra.CreateVolumeRequest
	runtime := newLifecycleRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/infra-gateway/volumes":
			posts.Add(1)
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode create body: %v", err)
			}
			writeVolumeData(w, http.StatusCreated, map[string]string{"name": "data"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/infra-gateway/volumes/data":
			if gets.Add(1) == 1 {
				writeVolumeData(w, http.StatusOK, Volume{Name: "data", SizeGiB: 10, Status: "pending"})
				return
			}
			writeVolumeData(w, http.StatusOK, Volume{Name: "data", SizeGiB: 10, Status: "detached"})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	created, err := runtime.CreateVolume(context.Background(), CreateVolumeRequest{
		Name: "data", SizeGiB: 10,
	})
	if err != nil {
		t.Fatalf("CreateVolume() error = %v", err)
	}
	if created.Status != "detached" {
		t.Fatalf("CreateVolume() status = %q, want detached", created.Status)
	}
	if gets.Load() != 2 {
		t.Fatalf("GET count = %d, want 2 (creating, then settled)", gets.Load())
	}
	want := infra.CreateVolumeRequest{Name: "data", SizeGib: 10}
	if body != want {
		t.Fatalf("create body = %#v, want %#v", body, want)
	}

}

func TestCreateVolumeReportsUntypedConflictWithoutRetrying(t *testing.T) {
	t.Parallel()
	var posts atomic.Int64
	runtime := newLifecycleRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		posts.Add(1)
		// infra-gateway maps a duplicate volume name to an untyped 500, and a
		// 500 may mean the create partially succeeded.
		w.WriteHeader(http.StatusInternalServerError)
	})

	_, err := runtime.CreateVolume(context.Background(), CreateVolumeRequest{Name: "data", SizeGiB: 10})
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("CreateVolume() error = %v, want the verbatim HTTP 500", err)
	}
	if posts.Load() != 1 {
		t.Fatalf("POST count = %d, want 1: an untyped 500 must not be retried", posts.Load())
	}
}

func TestGetVolumeReportsAbsenceAsNotFound(t *testing.T) {
	t.Parallel()
	runtime := newLifecycleRuntime(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})

	if _, err := runtime.GetVolume(context.Background(), "missing"); !errors.Is(err, ErrResourceNotFound) {
		t.Fatalf("GetVolume() error = %v, want ErrResourceNotFound", err)
	}
}

func TestResizeVolumePostsSizeAndWaitsForTheNewByteCount(t *testing.T) {
	t.Parallel()
	var body infra.ResizeVolumeRequest
	var gets atomic.Int64
	runtime := newLifecycleRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/infra-gateway/volumes/data/resize":
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode resize body: %v", err)
			}
			writeVolumeData(w, http.StatusOK, map[string]any{"name": "data", "size_gib": 20})
		case r.Method == http.MethodGet && r.URL.Path == "/api/infra-gateway/volumes/data":
			if gets.Add(1) == 1 {
				writeVolumeData(w, http.StatusOK, Volume{Name: "data", SizeGiB: 10, Status: "resizing"})
				return
			}

			writeVolumeData(w, http.StatusOK, Volume{Name: "data", SizeGiB: 20, Status: "detached"})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	resized, err := runtime.ResizeVolume(context.Background(), "data", 20)
	if err != nil {
		t.Fatalf("ResizeVolume() error = %v", err)
	}
	if body.SizeGib != 20 {
		t.Fatalf("resize body size = %d, want 20Gi", body.SizeGib)
	}
	if resized.SizeGiB != 20 || gets.Load() != 2 {
		t.Fatalf("ResizeVolume() = %#v after %d reads, want the settled read", resized, gets.Load())
	}
}

func TestUpdateVolumeTagsSendsTheComputedPatchAndReadsBack(t *testing.T) {
	t.Parallel()
	var patch infra.PatchTagsRequest
	desired := []Tag{{Key: "env", Value: "test"}, {Key: "owner", Value: "platform"}}
	runtime := newLifecycleRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPatch:
			if r.URL.Path != "/api/infra-gateway/volumes/data" {
				t.Errorf("patch path = %q", r.URL.Path)
			}
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				t.Errorf("decode patch body: %v", err)
			}
			writeVolumeData(w, http.StatusOK, Volume{Name: "data", SizeGiB: 10, Status: "detached"})
		case http.MethodGet:
			writeVolumeData(w, http.StatusOK, Volume{Name: "data", SizeGiB: 10, Status: "detached", Tags: desired})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})

	current := []Tag{{Key: "env", Value: "staging"}, {Key: "stale", Value: "yes"}}
	updated, err := runtime.UpdateVolumeTags(context.Background(), "data", current, desired)
	if err != nil {
		t.Fatalf("UpdateVolumeTags() error = %v", err)
	}
	// The gateway patches rather than replaces, so the removed key travels as an
	// explicit empty value and the unchanged keys are left out.
	want := []infra.PatchTagRequest{setTag("env", "test"), setTag("owner", "platform"), deleteTag("stale")}
	if patch.Tags == nil || !reflect.DeepEqual(*patch.Tags, want) {
		t.Fatalf("patch = %#v, want %#v", patch.Tags, want)
	}
	if !sameTags(updated.Tags, desired) {
		t.Fatalf("UpdateVolumeTags() tags = %#v, want %#v", updated.Tags, desired)
	}
}

func TestDeleteVolumeWaitsForAuthoritativeAbsence(t *testing.T) {
	t.Parallel()
	var gets atomic.Int64
	runtime := newLifecycleRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			writeVolumeData(w, http.StatusOK, map[string]string{"deletedId": "data"})
			return
		}
		if gets.Add(1) == 1 {
			writeVolumeData(w, http.StatusOK, Volume{Name: "data", SizeGiB: 10, Status: "deleting"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})

	if err := runtime.DeleteVolume(context.Background(), "data"); err != nil {
		t.Fatalf("DeleteVolume() error = %v", err)
	}
	if gets.Load() != 2 {
		t.Fatalf("GET count = %d, want 2 (deleting, then gone)", gets.Load())
	}
}

func TestDeleteVolumeReportsAttachedConflict(t *testing.T) {
	t.Parallel()
	runtime := newLifecycleRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		// infra-gateway refuses to delete a volume that is still attached.
		w.WriteHeader(http.StatusConflict)
	})

	if err := runtime.DeleteVolume(context.Background(), "data"); !errors.Is(err, ErrResourceConflict) {
		t.Fatalf("DeleteVolume() error = %v, want ErrResourceConflict", err)
	}
}

func TestValidateVolumeSize(t *testing.T) {
	for _, size := range []int64{-1, 0, 1, 3000, 3001} {
		err := ValidateVolumeSize(size)
		if (err == nil) != (size >= 1 && size <= 3000) {
			t.Errorf("ValidateVolumeSize(%d) = %v", size, err)
		}
	}
}

func writeVolumeData(w http.ResponseWriter, status int, value any) {
	if volume, ok := value.(Volume); ok {
		value = volumeData(volume)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"data": value})
}
