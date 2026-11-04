package cardkey

import "os"

// writeFileAtomic writes a sibling temporary file and atomically replaces the target.
// On Windows atomicReplace uses MoveFileEx(REPLACE_EXISTING|WRITE_THROUGH), so the old
// credential is never deleted before the new one is durable.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = atomicReplace(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}
