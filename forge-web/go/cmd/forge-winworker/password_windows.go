//go:build windows

package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// readPassword asks for the service account's password on the console, without showing what is typed.
func readPassword(account string, stderr io.Writer) (string, error) {
	fmt.Fprintf(stderr, "password of %s: ", account)
	console := windows.Handle(os.Stdin.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(console, &mode); err == nil {
		if err := windows.SetConsoleMode(console, mode&^windows.ENABLE_ECHO_INPUT); err == nil {
			defer windows.SetConsoleMode(console, mode)
		}
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	fmt.Fprintln(stderr)
	if err != nil && line == "" {
		return "", fmt.Errorf("no password for %s: %w", account, err)
	}
	return strings.TrimRight(line, "\r\n"), nil
}
