//go:build !linux

package managed

func collectHostResources() *HostResources {
	return nil
}
