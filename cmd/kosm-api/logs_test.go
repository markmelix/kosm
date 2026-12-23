package main

import (
	"net/url"
	"testing"
)

func TestLogOptions(t *testing.T) {
	t.Parallel()

	values, valid := logOptions(nil)
	if !valid || values.Get("follow") != "true" || values.Get("tailLines") != "100" {
		t.Fatalf("unexpected CLI defaults: %v", values)
	}

	values, valid = logOptions(url.Values{"follow": {"false"}, "tailLines": {"42"}})
	if !valid || values.Get("follow") != "false" || values.Get("tailLines") != "42" {
		t.Fatalf("unexpected snapshot options: %v", values)
	}

	_, valid = logOptions(url.Values{"tailLines": {"1001"}})
	if valid {
		t.Fatal("unbounded log request was accepted")
	}
}
