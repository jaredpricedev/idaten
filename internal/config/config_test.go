package config

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestTheSampleKeyWorksOnlyOnTheMachineItself(t *testing.T) {
	b, err := os.ReadFile("../../test/dev.env.example")
	if err != nil {
		t.Fatal(err)
	}
	sample := regexp.MustCompile(`MUSTER_ENCRYPTION_KEY=(\S+)`).FindStringSubmatch(string(b))
	t.Setenv("MUSTER_DATABASE_URL", "postgres://x")
	t.Setenv("MUSTER_LOCAL_LOGIN", "true")
	t.Setenv("MUSTER_ENCRYPTION_KEY", sample[1])
	for url, ok := range map[string]bool{"http://127.0.0.1:8080": true, "http://localhost:5173": true, "http://[::1]:8080": true,
		"https://chat.example.mil": false, "http://10.0.0.4": false, "https://localhost.example.mil": false} {
		t.Setenv("MUSTER_PUBLIC_URL", url)
		if _, err := Load(); (err == nil) != ok || err != nil && !strings.Contains(err.Error(), "sample key") {
			t.Errorf("%s: %v", url, err)
		}
	}
	t.Setenv("MUSTER_ENCRYPTION_KEY", "MTExMTExMTExMTExMTExMTExMTExMTExMTExMTExMTE=")
	if _, err := Load(); err != nil {
		t.Errorf("a key of one's own: %v", err)
	}
}
