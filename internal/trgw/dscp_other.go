//go:build !linux

package trgw

import "syscall"

func MarkEF(string, string, syscall.RawConn) error {
	return nil
}
