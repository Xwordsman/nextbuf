package media

import (
	"path/filepath"
	"regexp"
)

var uploadKeyPattern = regexp.MustCompile(`^[\pL\pM\pN_-]{1,86}\.[a-z0-9]{1,12}$`)
var uploadDirectory = regexp.MustCompile(`^[a-zA-Z0-9_-]+(/[a-zA-Z0-9_-]+)*$`)

func ValidUploadKey(key string) bool {
	return uploadKeyPattern.MatchString(key)
}

func ValidUploadDirectory(directory string) bool {
	return uploadDirectory.MatchString(directory) && filepath.IsLocal(filepath.FromSlash(directory))
}
