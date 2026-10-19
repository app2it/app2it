package models

import (
	"errors"
	"path"
	"strings"
)

// CleanRootDir normalizes a project root directory: a relative path inside the
// repository using forward slashes, without "." or ".." segments. "", "." and
// "/" mean the repository root and return "".
func CleanRootDir(dir string) (string, error) {
	dir = strings.Trim(strings.TrimSpace(dir), "/")
	if dir == "" || dir == "." {
		return "", nil
	}
	if len(dir) > 255 || strings.ContainsAny(dir, "\\\x00") {
		return "", errors.New("invalid root directory")
	}
	for _, seg := range strings.Split(dir, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", errors.New("the root directory must be a plain path inside the repository, like apps/web")
		}
	}
	return path.Clean(dir), nil
}
