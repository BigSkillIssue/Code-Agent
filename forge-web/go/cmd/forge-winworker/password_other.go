//go:build !windows

package main

import (
	"errors"
	"io"
)

// readPassword asks for a service account's password: there are such accounts on Windows only.
func readPassword(string, io.Writer) (string, error) {
	return "", errors.New("a service account exists on Windows only")
}
