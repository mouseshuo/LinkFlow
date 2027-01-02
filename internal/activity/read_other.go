//go:build (!windows && !darwin && !linux) || (android && !cgo)

package activity

func readLinks() []link { return nil }
