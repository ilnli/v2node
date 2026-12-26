//go:build !linux

package managed

import "errors"

func applyPortHopping(rules []PortHopRule) error {
	if len(rules) == 0 {
		return nil
	}
	return errors.New("hysteria2 port hopping is only supported on Linux")
}
