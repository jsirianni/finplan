//go:build !unix

package storage

func sqliteFile(path string) (string, error) { return path + "?" + sqlitePragmas, nil }
