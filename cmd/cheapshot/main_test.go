package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/newsdiff/cheapshot/internal/runner"
)

func TestRootCmd_LeavesPrintingTheErrorToMain(t *testing.T) {
	for _, args := range [][]string{{"run", "-i", "missing", "-p", "missing"}, {"run", "--no-such-flag"}} {
		t.Setenv("CHEAPSHOT_CONFIG", "missing")
		root := newRootCmd()
		var printed bytes.Buffer
		root.SetOut(&printed)
		root.SetErr(&printed)
		root.SetArgs(args)
		if err := root.Execute(); err == nil {
			t.Errorf("%v: expected an error", args)
		}
		if printed.Len() != 0 {
			t.Errorf("%v: main prints the error, cobra should print nothing, got %q", args, printed.String())
		}
	}
}

func TestExitStatus(t *testing.T) {
	if got := exitStatus(errors.Join(nil, fmt.Errorf("1 of 1: %w", runner.ErrUnserved))); got != 69 {
		t.Errorf("no call served: got %d", got)
	}
	if got := exitStatus(errors.New("1 of 1")); got != 1 {
		t.Errorf("any other failure: got %d", got)
	}
}

func TestRootCmd_TheLinesAndTheRecordNameItsVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) }))
	defer srv.Close()
	dir := t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	for name, text := range map[string]string{
		"config.yaml": "providers: {my-server: {base_url: '" + srv.URL + "'}}",
		"lineup.yaml": "default: l\nlineups: {l: {extraction: one, judgement: one}}\nprofiles: {one: {maker: a, model: m, call: openai-compatible, connection: my-server}}",
		"in.json":     `{"beds":[{"id":1,"name":"North wall"}],"notes":[],"logs":[],"last_sheet":[]}`,
	} {
		if err := os.WriteFile(in(name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CHEAPSHOT_CONFIG", in("config.yaml"))
	for file, args := range map[string][]string{
		"calls.jsonl": {"rank", "../../examples/delivery-note", "--calls", in("calls.jsonl")}, // each call fails, and has its line
		"out.run.json": {"call", "--workflow", "../../internal/step/testdata/project/garden/1-bed-log", "--data", "invented",
			"-i", in("in.json"), "-o", in("out.json")}, // it makes no call
	} {
		root := newRootCmd()
		root.SetArgs(append(args, "--lineup", in("lineup.yaml"), "--store", in("store")))
		err := root.Execute()
		text, _ := os.ReadFile(in(file))
		if want := `"cheapshot_version":"` + root.Version + `"`; root.Version != "dev" || !strings.Contains(strings.ReplaceAll(string(text), ": ", ":"), want) {
			t.Errorf("%s: want %s, got %v\n%s", file, want, err, text)
		}
	}
}
