// Command validate checks an NDJSON event stream against the AsyncAPI contract (SIM-26, SIM-25).
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/mrt3d-sim/simulator/internal/schema"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func defaultContracts() string {
	if d := os.Getenv("CONTRACTS_DIR"); d != "" {
		return d
	}
	return "../platform/contracts"
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("contracts", defaultContracts(), "contracts directory (env CONTRACTS_DIR)")
	fs.Usage = func() { fmt.Fprintln(stderr, "usage: validate [--contracts DIR] FILE.ndjson") }
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	file := fs.Arg(0)
	v, err := schema.Load(*dir)
	if err != nil {
		fmt.Fprintf(stderr, "validate: %v\n", err)
		return 2
	}
	f, err := os.Open(file)
	if err != nil {
		fmt.Fprintf(stderr, "validate: %v\n", err)
		return 2
	}
	defer f.Close()

	events, snaps, deltas, violations := 0, 0, 0, 0
	fail := func(line int, msg string) {
		violations++
		fmt.Fprintf(stdout, "%s:%d: %s\n", file, line, msg)
	}
	var lastSeq int64 = -1
	r := bufio.NewReader(f)
	for line := 1; ; line++ {
		raw, err := r.ReadBytes('\n')
		if len(raw) > 0 && len(trim(raw)) > 0 {
			events++
			check(v, raw, line, events == 1, &lastSeq, &snaps, &deltas, fail)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			fmt.Fprintf(stderr, "validate: read %s: %v\n", file, err)
			return 2
		}
	}
	if events == 0 {
		fail(0, "no events in file")
	}
	if violations > 0 {
		fmt.Fprintf(stdout, "%s: %d events (%d snapshots, %d deltas), %d violations\n", file, events, snaps, deltas, violations)
		return 1
	}
	fmt.Fprintf(stdout, "%s: %d events (%d snapshots, %d deltas), 0 violations\n", file, events, snaps, deltas)
	return 0
}

func trim(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r' || b[len(b)-1] == ' ' || b[len(b)-1] == '\t') {
		b = b[:len(b)-1]
	}
	return b
}

func check(v *schema.Validator, raw []byte, line int, first bool, lastSeq *int64, snaps, deltas *int, fail func(int, string)) {
	var head struct {
		Type string `json:"type"`
		Seq  *int64 `json:"seq"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		fail(line, fmt.Sprintf("invalid JSON: %v", err))
		return
	}
	switch head.Type {
	case "snapshot":
		*snaps++
	case "delta":
		*deltas++
	}
	if first && head.Type != "snapshot" {
		fail(line, "first event must be a snapshot")
	}
	if err := v.Event(raw); err != nil {
		fail(line, err.Error())
	}
	if head.Seq != nil {
		if *head.Seq < *lastSeq {
			fail(line, fmt.Sprintf("seq %d decreased from %d", *head.Seq, *lastSeq))
		}
		*lastSeq = *head.Seq
	}
}
