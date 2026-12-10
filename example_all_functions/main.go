// Walkthrough of every function in the ediFabric Native X12 C ABI.
//
// Each section calls one group of entry points and prints the result, so the
// output doubles as a reference for what each call returns.
//
// Usage (from the repository root):
//
//	go run ./example_all_functions
//	go run ./example_all_functions --serial YOUR_SERIAL
//	go run ./example_all_functions --lib /path/to/edifabric-x12-tools.dll
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	ef "github.com/EdiFabric/edifabric-go-bindings/v2"
)

// Free plan serial published in the ediFabric Native documentation.
const defaultSerial = "bd96a836feca45cb91c86ee65d281f52"

var (
	mapPath          string
	model837PPath    string
	sampleEDI        []byte
	sampleEDIInvalid []byte
	parseConfig      []byte
	splitConfig      []byte
)

// Validation levels are 0 - no validation; 1 - syntax only; 2 - limits and codes; 3 - balancing; 4 - inter segment. The levels match the HIPAA SNIP validation levels.
var parseSettings = map[string]any{
	"validate": map[string]any{
		"regex":          nil,
		"date_format":    nil,
		"time_format":    nil,
		"skip_seq_count": false,
		"skip_hl_seq":    false,
		"snip_level":     4,
		"max_errors":     100,
	},
	"ack": map[string]any{
		"supress_ta1":   false,
		"ak901p":        false,
		"gen_for_valid": true,
		"gen997":        false,
	},
}

type modelMap struct {
	Default *string                   `json:"default"`
	Maps    map[string]map[string]any `json:"maps"`
}

func section(title string) {
	fmt.Println()
	fmt.Println(strings.Repeat("=", 70))
	fmt.Println(title)
	fmt.Println(strings.Repeat("=", 70))
}

func preview(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit] + " ..."
}

func must[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func readMap() modelMap {
	var m modelMap
	check(json.Unmarshal(must(os.ReadFile(mapPath)), &m))
	return m
}

// loadLocalMap loads map/map.json and points each entry at the local map folder.
func loadLocalMap() modelMap {
	m := readMap()
	mapDir := must(filepath.Abs(filepath.Dir(mapPath)))
	for _, entry := range m.Maps {
		entry["location"] = mapDir
	}
	return m
}

// loadOnlineMap loads map/map.json and resolves unmapped transaction sets online with the serial.
func loadOnlineMap(serial string) modelMap {
	m := readMap()
	m.Default = &serial
	return m
}

func printMap(m modelMap) {
	keys := make([]string, 0, len(m.Maps))
	for key := range m.Maps {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	listed := strings.Join(keys, ", ")
	if listed == "" {
		listed = "(none)"
	}
	def := ""
	if m.Default != nil {
		def = *m.Default
	}
	fmt.Printf("  SetMap <- %s\n", mapPath)
	fmt.Printf("  default=%q, local maps=%s\n", def, listed)
}

// demoErrors calls GetError, RawGetError, FreeError.
func demoErrors() {
	section("Error messages: GetError, RawGetError, FreeError")

	for _, code := range []int{ef.CodeInsufficientCapacity, ef.CodeMapNotSet, ef.CodeLicenseNotSet} {
		fmt.Printf("  GetError(%3d) -> %s\n", code, ef.GetError(code))
	}

	// The raw export hands back a heap pointer that the caller owns.
	ptr := must(ef.RawGetError(ef.CodeTokenExpired))
	message := ef.DecodeString(ptr)
	ef.FreeError(ptr)
	fmt.Printf("  RawGetError(631) -> %s\n", message)
	fmt.Println("  FreeError(ptr) released the string")
}

// demoLogging calls InitLogger, GetAppVersion.
func demoLogging(logPath string) {
	section("Lifecycle: InitLogger, GetAppVersion")

	check(ef.InitLogger(logPath, ef.LogTrace))
	fmt.Printf("  InitLogger -> logging to %s\n", logPath)
	fmt.Printf("  GetAppVersion -> %d\n", must(ef.GetAppVersion()))
}

// demoTokenExpiration calls GetTokenExpiration.
func demoTokenExpiration() {
	section("Licensing: GetTokenExpiration")

	ticks := must(ef.GetTokenExpiration())
	when := "no token set"
	if ticks != 0 {
		when = ef.TicksToTime(ticks).String()
	}
	fmt.Printf("  GetTokenExpiration -> %d (%s)\n", ticks, when)
}

// demoSetOnlineMap calls SetMap.
func demoSetOnlineMap(serial string) {
	section("Model map: SetMap online, default is the serial key")

	m := loadOnlineMap(serial)
	check(ef.SetMap(must(json.Marshal(m))))
	printMap(m)
}

// demoSetLocalMap calls SetMap.
func demoSetLocalMap() {
	section("Model map: SetMap local, default is blank")

	m := loadLocalMap()
	check(ef.SetMap(must(json.Marshal(m))))
	printMap(m)
}

// demoParse calls Parse in mode 1.
func demoParse() []byte {
	section("Parse: Parse (mode 1, JSON only)")

	output, offset, err := ef.Parse(sampleEDI, ef.ParseJSON, nil)
	check(err)
	fmt.Printf("  %d bytes of JSON, offset=%d\n", len(output), offset)
	fmt.Printf("  %s\n", preview(string(output), 400))
	return output
}

// demoParseValidate calls Parse in mode 2.
func demoParseValidate() {
	section("Parse: Parse (mode 2, JSON + validation report)")

	output, offset, err := ef.Parse(sampleEDIInvalid, ef.ParseJSONValidate, parseConfig)
	check(err)
	fmt.Printf("  %d bytes total, validation starts at offset %d\n", len(output), offset)
	fmt.Printf("  validation -> %s\n", preview(string(output[offset:]), 400))
}

// demoParseAck calls Parse in mode 3.
func demoParseAck(title string, edi []byte) {
	section(title)

	output, offset, err := ef.Parse(edi, ef.ParseJSONValidateAck, parseConfig)
	check(err)
	fmt.Printf("  %d bytes total, report starts at offset %d\n", len(output), offset)
	fmt.Printf("  report -> %s\n", preview(string(output[offset:]), 600))
}

// demoSplit calls StartSplit, Split, GetResult.
func demoSplit() {
	section("Split: StartSplit, Split, GetResult")

	check(ef.StartSplit(sampleEDI, ef.ParseJSON, splitConfig))
	for step := 1; ; step++ {
		size, offset, isLast, err := ef.Split()
		check(err)
		var payload []byte
		if size > 0 {
			payload = must(ef.GetResult(size))
		}
		fmt.Printf("  step %d: size=%d offset=%d last=%t\n", step, size, offset, isLast)
		if len(payload) > 0 {
			fmt.Printf("    %s\n", preview(string(payload), 160))
		}
		if isLast {
			break
		}
	}
}

// demoBuild calls Build.
func demoBuild(parsedJSON []byte) {
	section("Build: Build")

	edi := string(must(ef.Build(parsedJSON, "\r\n")))
	fmt.Printf("  %d bytes of X12\n", len(edi))
	fmt.Println("  " + strings.TrimRight(strings.ReplaceAll(edi, "\r\n", "\n  "), " \n"))
}

// demoMerge calls StartMerge, Merge, GetResult.
func demoMerge(parsedJSON []byte) {
	section("Merge: StartMerge, Merge, GetResult")

	check(ef.StartMerge(parsedJSON))
	count := 0
	for {
		size := must(ef.Merge())
		if size == 0 {
			break
		}
		count++
		fmt.Printf("  segment %2d: %s\n", count, must(ef.GetResult(size)))
	}
	fmt.Printf("  Merge produced %d segments\n", count)
}

// demoIterators calls the IterSplit and IterMerge convenience wrappers.
func demoIterators(parsedJSON []byte) {
	section("Convenience wrappers: IterSplit, IterMerge")

	var sizes []int
	for part, err := range ef.IterSplit(sampleEDI, ef.ParseJSON, splitConfig) {
		check(err)
		sizes = append(sizes, len(part.Payload))
	}
	fmt.Printf("  IterSplit -> %d payloads, sizes %v\n", len(sizes), sizes)

	segments := 0
	for _, err := range ef.IterMerge(parsedJSON) {
		check(err)
		segments++
	}
	fmt.Printf("  IterMerge -> %d segments\n", segments)
}

// demoModels calls AddModel, CountModels, RemoveModel.
func demoModels() {
	section("Models by value: AddModel, CountModels, RemoveModel, ClearModels")

	model := must(os.ReadFile(model837PPath))
	check(ef.AddModel(model, ""))
	fmt.Println("  AddModel <- map/model837P.json (no key: added under each message's keys)")
	check(ef.AddModel(model, "837:005010X222A1:ACME"))
	fmt.Println("  AddModel <- the same model under the key 837:005010X222A1:ACME")
	fmt.Println("  CountModels ->", must(ef.CountModels()))
	check(ef.RemoveModel("837:005010X222A1:ACME"))
	fmt.Println("  RemoveModel(837:005010X222A1:ACME) -> CountModels", must(ef.CountModels()))
	var nativeErr *ef.Error
	if err := ef.RemoveModel("850"); errors.As(err, &nativeErr) {
		fmt.Printf("  RemoveModel(850) -> %d %s\n", nativeErr.Code, nativeErr.Message)
	}
}

// demoTypedNumbers parses with json.typed_numbers and builds back with BuildWithModels.
func demoTypedNumbers() []byte {
	section("Typed numbers: Parse with json.typed_numbers, BuildWithModels")

	output, _, err := ef.Parse(sampleEDI, ef.ParseJSON, []byte(`{"json":{"typed_numbers":true}}`))
	check(err)
	fmt.Println("  R and Nn elements are JSON numbers:", preview(string(output), 300))
	edi := must(ef.BuildWithModels(output, lineEnding(), ""))
	fmt.Printf("  BuildWithModels -> %d bytes of X12, by the model of each transaction\n", len(edi))
	fmt.Println(preview(string(edi), 400))
	return output
}

// demoParseStream calls ParseStream with a file and with a buffer.
func demoParseStream() {
	section("Streaming parse: ParseStream to a file")

	file := must(os.CreateTemp("", "837p-*.json"))
	defer os.Remove(file.Name())
	length, offset, err := ef.ParseStream(sampleEDI, file, ef.ParseJSONValidate, parseConfig)
	check(errors.Join(err, file.Close()))
	fmt.Printf("  ParseStream -> %d bytes written to %s, validation from byte %d\n", length, file.Name(), offset)

	var buffer bytes.Buffer
	length, _, err = ef.ParseStream(sampleEDI, &buffer, ef.ParseJSON, nil)
	check(err)
	fmt.Printf("  ParseStream to a bytes.Buffer -> %d bytes\n", length)
}

// demoSessions opens two splits on two goroutines, then a merge and a merge by the models.
func demoSessions(typedJSON []byte) {
	section("Sessions: OpenSplit on two goroutines, OpenMerge, OpenMergeWithModels")

	// Two splits at once, each on its own goroutine: StartSplit allows only one.
	sizes := make([][]int, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range sizes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			session, err := ef.OpenSplit(sampleEDI, ef.ParseJSON, splitConfig)
			if err != nil {
				errs[i] = err
				return
			}
			defer session.Close()
			for part, err := range session.All() {
				if err != nil {
					errs[i] = err
					return
				}
				sizes[i] = append(sizes[i], len(part.Payload))
			}
		}()
	}
	wg.Wait()
	check(errors.Join(errs...))
	for i, list := range sizes {
		fmt.Printf("  OpenSplit %d -> sizes %v\n", i+1, list)
	}

	parsed, _, err := ef.Parse(sampleEDI, ef.ParseJSON, nil)
	check(err)
	merge := must(ef.OpenMerge(parsed))
	segments := 0
	for _, err := range merge.All() {
		check(err)
		segments++
	}
	check(merge.Close())
	fmt.Printf("  OpenMerge -> %d segments\n", segments)

	withModels := must(ef.OpenMergeWithModels(typedJSON, ""))
	defer withModels.Close()
	var first []byte
	segments = 0
	for segment, err := range withModels.All() {
		check(err)
		if first == nil {
			first = segment
		}
		segments++
	}
	fmt.Printf("  OpenMergeWithModels (typed numbers) -> %d segments, first %s\n", segments, first)
}

func lineEnding() string {
	if runtime.GOOS == "windows" {
		return string([]byte{13, 10})
	}
	return string([]byte{10})
}

// demoTeardown calls ClearCache, ShutdownLogger.
func demoTeardown() {
	section("Teardown: ClearCache, ShutdownLogger")

	check(ef.ClearCache())
	fmt.Println("  ClearCache -> map, models, license, sessions, stream state and results reset")
	check(ef.ShutdownLogger())
	fmt.Println("  ShutdownLogger -> logger stopped")
}

// runDemos runs every demo and converts an *ef.Error panic into an error.
func runDemos(serial string) (err error) {
	defer func() {
		if r := recover(); r != nil {
			var nativeErr *ef.Error
			if e, ok := r.(error); ok && errors.As(e, &nativeErr) {
				err = nativeErr
				return
			}
			panic(r)
		}
	}()

	// EnsureToken licenses the process on every plan: Community and the demo serial are checked online on every
	// operation, and Developer, Enterprise and Perpetual get a cached token.
	check(ef.EnsureToken(serial, 3600))
	fmt.Println("  EnsureToken -> ok")

	demoTokenExpiration()

	demoSetLocalMap()

	parsedJSON := demoParse()

	demoSetOnlineMap(serial)

	demoParseValidate()
	demoParseAck("Parse: Parse (mode 3, JSON + validation + acknowledgment)", sampleEDI)
	demoParseAck("Parse: Parse (mode 3, invalid file, JSON + validation + acknowledgment)", sampleEDIInvalid)
	demoSplit()
	demoBuild(parsedJSON)
	demoMerge(parsedJSON)
	demoIterators(parsedJSON)

	// Native 2.0.0
	demoModels()
	typedJSON := demoTypedNumbers()
	demoParseStream()
	demoSessions(typedJSON)
	check(ef.ClearModels())
	fmt.Println("  ClearModels -> the models added are removed; the map stays")
	demoTeardown()
	return nil
}

func run() int {
	serialFlag := flag.String("serial", "", "license serial (default: EDIFABRIC_SERIAL or the free plan serial)")
	libFlag := flag.String("lib", "", "path to edifabric-x12-tools.dll/.so/.dylib or its folder")
	rootFlag := flag.String("root", ".", "folder that contains the edi and map folders")
	flag.Parse()

	serial := *serialFlag
	if serial == "" {
		serial = os.Getenv("EDIFABRIC_SERIAL")
	}
	if serial == "" {
		serial = defaultSerial
	}

	mapPath = filepath.Join(*rootFlag, "map", "map.json")
	model837PPath = filepath.Join(*rootFlag, "map", "model837P.json")
	sampleEDI = must(os.ReadFile(filepath.Join(*rootFlag, "edi", "837p.txt")))
	sampleEDIInvalid = must(os.ReadFile(filepath.Join(*rootFlag, "edi", "837p_error.txt")))
	parseConfig = must(json.Marshal(parseSettings))
	splitSettings := map[string]any{"split": map[string]any{"segment_id": "LX", "segment_depth": 6, "loop_id": "2400"}}
	for key, value := range parseSettings {
		splitSettings[key] = value
	}
	splitConfig = must(json.Marshal(splitSettings))

	section("Load: LoadLibrary")
	library, err := ef.LoadLibrary(*libFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("  loaded %s\n", library.Path)

	demoErrors()

	demoLogging("edifabric.log")
	// Release the log file. On the success path demoTeardown already shut the logger down.
	defer ef.ShutdownLogger()

	if err := runDemos(serial); err != nil {
		fmt.Fprintf(os.Stderr, "\n%v\n", err)
		fmt.Fprintln(os.Stderr, "Check that the serial is valid and that map/map.json resolves the "+
			"transaction set to a local model file under map/.")
		return 1
	}

	section("Finished")
	fmt.Println("Every entry point in c-abi-edifabric_x12_tools.h was called.")
	return 0
}

func main() {
	os.Exit(run())
}
