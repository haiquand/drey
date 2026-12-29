package main

import (
	"fmt"
	"io"
	"os"
)

func readCLIInput(target string, stdin io.Reader) ([]byte, os.FileMode, error) {
	if target == "-" {
		data, err := io.ReadAll(stdin)
		if err != nil {
			return nil, 0, fmt.Errorf("read standard input: %w", err)
		}
		return data, 0o644, nil
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(target); err == nil {
		mode = info.Mode().Perm()
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return nil, 0, err
	}
	return data, mode, nil
}
