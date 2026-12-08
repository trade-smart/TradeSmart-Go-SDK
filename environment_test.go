package tradesmart

import (
	"os"
	"runtime"
	"testing"
)

var _ environment = (*fakeEnvironment)(nil)

func TestProcessEnvironment(t *testing.T) {
	t.Setenv("TRADESMART_SYNTHETIC_PROBE", " value ")
	var env environment = processEnvironment{}
	if v, ok := env.Get("TRADESMART_SYNTHETIC_PROBE"); !ok || v != " value " {
		t.Errorf("Get = %q, %v; want the value as set", v, ok)
	}
	if _, ok := env.Get("TRADESMART_SYNTHETIC_UNSET_PROBE"); ok {
		t.Error("an unset variable is reported as set")
	}
	wantPlat := platformPosix
	if runtime.GOOS == "windows" {
		wantPlat = platformWindows
	}
	if env.Platform() != wantPlat || hostPlatform() != wantPlat {
		t.Errorf("Platform = %v, want %v", env.Platform(), wantPlat)
	}
	if home, err := os.UserHomeDir(); err == nil && env.HomeDir() != home {
		t.Errorf("HomeDir = %q, want %q", env.HomeDir(), home)
	}
	if cwd, err := os.Getwd(); err == nil && env.Cwd() != cwd {
		t.Errorf("Cwd = %q, want %q", env.Cwd(), cwd)
	}
}

func TestEnvValueStripsAndTreatsBlankAsUnset(t *testing.T) {
	env := testEnv(t)
	env.vars["A"] = " a\n"
	env.vars["B"] = " \t\n"
	if v, ok := envValue(env, "A"); !ok || v != "a" {
		t.Errorf("A = %q, %v", v, ok)
	}
	if v, ok := envValue(env, "B"); ok {
		t.Errorf("blank B = %q, %v; want unset", v, ok)
	}
	if v, ok := envValue(env, "C"); ok {
		t.Errorf("unset C = %q, %v", v, ok)
	}
}
