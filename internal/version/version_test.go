package version

import "testing"

func TestInfo(t *testing.T) {
	got := Info("drey-server")
	want := "drey-server 0.0.0-dev"
	if got != want {
		t.Fatalf("Info() = %q, want %q", got, want)
	}
}
