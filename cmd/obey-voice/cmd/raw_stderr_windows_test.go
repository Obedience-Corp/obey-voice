package cmd

import "golang.org/x/sys/windows"

// writeRawStderr writes the process's standard error handle, not os.Stderr.
func writeRawStderr(text string) error {
	handle, err := windows.GetStdHandle(windows.STD_ERROR_HANDLE)
	if err != nil {
		return err
	}
	_, err = windows.Write(handle, []byte(text))
	return err
}
