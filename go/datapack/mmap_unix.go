//go:build unix

package datapack

import (
	"errors"
	"math"
	"os"
	"syscall"
)

func mapFile(f *os.File) ([]byte, error) {
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	fd := f.Fd()
	if st.Size() == 0 || st.Size() > math.MaxInt || fd > math.MaxInt {
		return nil, errCorrupt
	}
	return syscall.Mmap(int(fd), 0, int(st.Size()), syscall.PROT_READ, syscall.MAP_SHARED)
}

func unmapFile(b []byte) error {
	if b == nil {
		return errors.New("data package: nothing mapped")
	}
	return syscall.Munmap(b)
}
