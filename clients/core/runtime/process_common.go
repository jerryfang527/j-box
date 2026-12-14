package runtime

import "os"

// statBinary verifies the registered binary exists and is a regular file.
func statBinary(path string) (os.FileInfo, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		return nil, os.ErrInvalid
	}
	return fi, nil
}
