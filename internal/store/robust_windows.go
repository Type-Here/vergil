package store

import "syscall"

const errorSharingViolation syscall.Errno = 32

func isTransient(err error) bool {
	return errorsIsAny(err, syscall.ERROR_ACCESS_DENIED, errorSharingViolation)
}
