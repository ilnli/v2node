//go:build !linux

package managed

func collectNetworkStatus() *NetworkStatus {
	return nil
}
