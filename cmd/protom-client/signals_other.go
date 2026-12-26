//go:build !unix

package main

func watchStatusSignal(func()) func() { return func() {} }
