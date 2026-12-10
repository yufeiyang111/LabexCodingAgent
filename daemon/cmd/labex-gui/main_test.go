package main

import (
	"reflect"
	"testing"
)

func TestParseGUIMode(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		want    guiMode
		wantErr bool
	}{
		{name: "default launcher", args: nil, want: guiModeLauncher},
		{name: "host mode", args: []string{"--host"}, want: guiModeHost},
		{name: "install runtime mode", args: []string{"--install-runtime"}, want: guiModeInstallRuntime},
		{name: "reject extra args", args: []string{"--host", "http://evil.example"}, wantErr: true},
		{name: "reject token flag", args: []string{"--token=secret"}, wantErr: true},
		{name: "reject arbitrary url", args: []string{"http://127.0.0.1:43127/"}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseGUIMode(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for args %v, got mode %v", tc.args, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for args %v: %v", tc.args, err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("mode = %v, want %v", got, tc.want)
			}
		})
	}
}
