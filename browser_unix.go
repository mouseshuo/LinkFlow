//go:build linux || darwin

package main

// On Linux and macOS the manifest's location is itself the registration.
func registerBrowser(name, path string, remove bool) error { return nil }
