//go:build !linux

package managed

import (
	"encoding/json"
	"errors"
)

func collectNetworkStatus() *NetworkStatus {
	return nil
}

func optimizeNetwork(raw json.RawMessage) (NetworkOptimizeResult, error) {
	return NetworkOptimizeResult{}, errors.New("network optimization is only supported on Linux")
}
