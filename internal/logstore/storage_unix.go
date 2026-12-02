//go:build !windows

package logstore

import "os"

func openRotationCandidate(path string) (*os.File, error) { return os.Open(path) }

func openCompressionSource(path string) (*os.File, error) { return os.Open(path) }

func closeBeforeCompressionRemoval(f *os.File) error { return f.Close() }

func removeCompressionSource(f *os.File) error { return os.Remove(f.Name()) }
