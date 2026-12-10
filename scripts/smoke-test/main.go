// Command smoke-test checks that the native package's embedded library loads, and calls
// every 2.0.0 function on it. Build it, then run it from a folder with no copy of the library.
//
// EDIFABRIC_SAMPLES is the repository folder with map/model837P.json and edi/837p.txt. Uses
// the demo serial unless EDIFABRIC_SERIAL is set: one token and a few parses, inside its
// daily quota. EDIFABRIC_X12_LIB checks a library that isn't embedded.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	_ "github.com/EdiFabric/edifabric-go-bindings/native/v2"
	edifabricx12 "github.com/EdiFabric/edifabric-go-bindings/v2"
)

func main() {
	lib, err := edifabricx12.LoadLibrary("")
	check(err)
	fmt.Println("loaded", lib.Path)
	if os.Getenv("EDIFABRIC_X12_LIB") == "" &&
		!strings.Contains(lib.Path, string(filepath.Separator)+"edifabric-x12"+string(filepath.Separator)) {
		fail(fmt.Errorf("expected the library extracted from the native package, got %s", lib.Path))
	}
	version, err := edifabricx12.GetAppVersion()
	check(err)
	fmt.Println("GetAppVersion ->", version)
	expect(version >= 200, "ediFabric Native 2.0.0 or later")

	// The license check uses OpenSSL on Linux, which loading alone doesn't.
	serial := os.Getenv("EDIFABRIC_SERIAL")
	if serial == "" {
		serial = "bd96a836feca45cb91c86ee65d281f52"
	}
	check(edifabricx12.EnsureToken(serial, 3600))
	fmt.Println("EnsureToken -> ok")

	samples := os.Getenv("EDIFABRIC_SAMPLES")
	if samples == "" {
		fail(errors.New("set EDIFABRIC_SAMPLES to the folder with map/ and edi/"))
	}

	// Models by value: the sample model, so nothing is downloaded.
	model, err := os.ReadFile(filepath.Join(samples, "map", "model837P.json"))
	check(err)
	check(edifabricx12.AddModel(model, ""))
	count, err := edifabricx12.CountModels()
	check(err)
	expect(count > 0, "AddModel, CountModels")
	edi, err := os.ReadFile(filepath.Join(samples, "edi", "837p.txt"))
	check(err)

	// Typed numbers, then BuildWithModels back to the same EDI.
	typed := []byte(`{"json":{"typed_numbers":true}}`)
	output, offset, err := edifabricx12.Parse(edi, edifabricx12.ParseJSONValidate, typed)
	check(err)
	transactions := output[:offset]
	expect(bytes.Contains(bytes.ReplaceAll(transactions, []byte(" "), nil), []byte(`"TotalClaimChargeAmount_02":100,`)),
		"Parse with typed numbers")
	rebuilt, err := edifabricx12.BuildWithModels(transactions, "\n", "")
	check(err)
	expect(clean(rebuilt) == clean(edi), "BuildWithModels round trip")

	// ParseStream writes what Parse returns; an error from the writer stops it and is returned.
	var streamed bytes.Buffer
	length, _, err := edifabricx12.ParseStream(edi, &streamed, edifabricx12.ParseJSONValidate, typed)
	check(err)
	expect(bytes.Equal(streamed.Bytes(), output) && length == int64(len(output)), "ParseStream == Parse")
	errFull := errors.New("disk full")
	_, _, err = edifabricx12.ParseStream(edi, failingWriter{errFull}, edifabricx12.ParseJSON, nil)
	expect(errors.Is(err, errFull), "ParseStream returns the writer's error")

	// Two split sessions on two goroutines at once.
	splitConfig := []byte(`{"split":{"segment_id":"LX","segment_depth":6,"loop_id":"2400"}}`)
	counts := make([]int, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range counts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			session, err := edifabricx12.OpenSplit(edi, edifabricx12.ParseJSON, splitConfig)
			if err != nil {
				errs[i] = err
				return
			}
			defer session.Close()
			for _, err := range session.All() {
				if err != nil {
					errs[i] = err
					return
				}
				counts[i]++
			}
		}()
	}
	wg.Wait()
	check(errors.Join(errs...))
	expect(counts[0] > 0 && counts[0] == counts[1], fmt.Sprintf("two split sessions at once (%d, %d)", counts[0], counts[1]))

	// A merge by the models gives the segments BuildWithModels gives.
	merge, err := edifabricx12.OpenMergeWithModels(transactions, "")
	check(err)
	var merged bytes.Buffer
	for segment, err := range merge.All() {
		check(err)
		merged.Write(segment)
	}
	check(merge.Close())
	built, err := edifabricx12.BuildWithModels(transactions, "", "")
	check(err)
	expect(bytes.Equal(merged.Bytes(), built), "OpenMergeWithModels")
	_, err = merge.Next()
	expect(errors.Is(err, edifabricx12.ErrSessionClosed), "a closed session can't be used")

	check(edifabricx12.ClearModels())
	count, err = edifabricx12.CountModels()
	check(err)
	expect(count == 0, "ClearModels")
	var nativeErr *edifabricx12.Error
	err = edifabricx12.RemoveModel("837")
	expect(errors.As(err, &nativeErr) && nativeErr.Code == edifabricx12.CodeModelNotFound, "RemoveModel of a key never added -> 642")
	fmt.Println("smoke test passed")
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func clean(data []byte) string {
	return strings.TrimSpace(strings.ReplaceAll(string(data), "\r", ""))
}

func expect(condition bool, what string) {
	if !condition {
		fail(errors.New("FAILED: " + what))
	}
	fmt.Println("ok:", what)
}

func check(err error) {
	if err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
