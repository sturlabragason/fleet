//go:build !linux && !darwin

package proc

// BootID is "" where fleet has no boot id to read: lost detection is off
// and an agent that ended with the machine shows gone (ADR-297).
func BootID() string { return "" }
