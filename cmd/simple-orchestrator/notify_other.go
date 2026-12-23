//go:build !windows && !darwin && !linux

package main

func showNotification(title, body string) error { return nil }
