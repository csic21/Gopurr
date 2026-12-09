//go:build !windows && !darwin && !linux

package main

func pidZombie(int) bool { return false }
