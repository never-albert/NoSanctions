package main

import "testing"

func TestIsASCII(t *testing.T) {
	if !isASCII(`C:\Users\Ivan\x`) || isASCII(`C:\Users\Иван\x`) {
		t.Fatal("isASCII")
	}
	if toolBase("/tmp/ok") != "/tmp/ok" {
		t.Fatal("toolBase")
	}
}
