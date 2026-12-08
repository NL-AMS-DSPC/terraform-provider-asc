# A 10 GiB block volume. Capacity can only grow, up to 3000 GiB.
resource "asc_volume" "example" {
  name = "example-data"
  size_gib = 10

  tags = {
    env = "production"
  }
}
