package main

import (
	"flag"
	"io"
	"reflect"
	"testing"
)

func TestSplitFlags(t *testing.T) {
	newFS := func() *flag.FlagSet {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		fs.Bool("follow", false, "")
		fs.Bool("f", false, "")
		fs.Int("line", 0, "")
		fs.String("o", "", "")
		return fs
	}

	tests := []struct {
		name     string
		args     []string
		wantFlag []string
		wantPos  []string
		wantErr  bool
	}{
		{"interspersed bool and value flags", []string{"file.log", "--follow", "--line", "10"}, []string{"--follow", "--line", "10"}, []string{"file.log"}, false},
		{"equals syntax", []string{"--line=7", "file.log", "-f"}, []string{"--line=7", "-f"}, []string{"file.log"}, false},
		{"single dash is positional", []string{"-o", "-", "file.log"}, []string{"-o", "-"}, []string{"file.log"}, false},
		{"bare dash positional", []string{"--follow", "-"}, []string{"--follow"}, []string{"-"}, false},
		{"double dash delimiter preserves trailing flags", []string{"-f", "--", "--line", "-f"}, []string{"-f"}, []string{"--line", "-f"}, false},
		{"missing value after bool flag", []string{"--follow", "--line"}, nil, nil, true},
		{"missing value after positional", []string{"file.log", "-o"}, nil, nil, true},
		{"unknown flag passed through for FlagSet", []string{"--unknown", "file.log"}, []string{"--unknown"}, []string{"file.log"}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotFlag, gotPos, err := splitFlags(newFS(), tt.args)
			if (err != nil) != tt.wantErr {
				t.Fatalf("splitFlags(%q) err = %v; wantErr=%v", tt.args, err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if !reflect.DeepEqual(gotFlag, tt.wantFlag) || !reflect.DeepEqual(gotPos, tt.wantPos) {
				t.Fatalf("splitFlags(%q) = (%q, %q); want (%q, %q)", tt.args, gotFlag, gotPos, tt.wantFlag, tt.wantPos)
			}
		})
	}
}
