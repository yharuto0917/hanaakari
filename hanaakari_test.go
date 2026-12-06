package hanaakari_test

import (
	"testing"

	"github.com/yharuto0917/hanaakari"
)

func TestName(t *testing.T) {
	t.Parallel()

	if hanaakari.Name != "hanaakari" {
		t.Fatalf("got %q, want %q", hanaakari.Name, "hanaakari")
	}
}
