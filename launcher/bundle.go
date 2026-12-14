package main

import (
	"archive/zip"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// Nix installs the files alongside the launcher. The portable version
// carries a zip payload, unpacked once so Firecracker can mmap guest RAM.
func assets() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	archive, err := zip.OpenReader(exe)
	if errors.Is(err, zip.ErrFormat) {
		return filepath.Join(filepath.Dir(exe), "../libexec/instant-boot"), nil
	}
	if err != nil {
		return "", err
	}
	defer archive.Close()
	key, err := hex.DecodeString(archive.Comment)
	if err != nil || len(key) != 32 {
		return "", errors.New("invalid bundle identifier")
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	base := filepath.Join(cache, "instant-boot")
	target := filepath.Join(base, archive.Comment)
	if _, err := os.Stat(target); err == nil {
		return target, nil
	}
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(base, ".extract-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	for _, file := range archive.File {
		if err := extract(tmp, file); err != nil {
			return "", err
		}
	}
	// Concurrent first launches may race. Only publish a complete tree.
	if err := os.Rename(tmp, target); err != nil {
		if _, statErr := os.Stat(target); statErr != nil {
			return "", err
		}
	}
	return target, nil
}

func extract(dir string, file *zip.File) error {
	if filepath.Base(file.Name) != file.Name {
		return errors.New("invalid bundle member")
	}
	src, err := file.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	mode := os.FileMode(0400)
	if file.Name == "firecracker" {
		mode = 0500
	}
	dst, err := os.OpenFile(filepath.Join(dir, file.Name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	return errors.Join(err, dst.Close())
}
