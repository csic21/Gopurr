//go:build !darwin

package update

func platformVersion() (string, error) {
	return "", nil
}
