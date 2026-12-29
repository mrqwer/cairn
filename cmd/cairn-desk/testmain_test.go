package main

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("CAIRN_DESK_TEST_ECHO") == "1" {
		echoTool()
		os.Exit(0)
	}
	os.Exit(m.Run())
}
