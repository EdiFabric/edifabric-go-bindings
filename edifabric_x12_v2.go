package edifabricx12

import (
	"errors"
	"fmt"
	"io"
	"iter"
	"reflect"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

// The exports added in ediFabric Native 2.0.0. A 1.x library loads without them; the
// functions below return an error when the loaded library doesn't have the one they need.
var (
	cAddModel        func(key *byte, keyLength int32, model *byte, modelLength int32) int32
	cRemoveModel     func(key *byte, keyLength int32) int32
	cClearModels     func() int32
	cCountModels     func() int32
	cBuildWithModels func(input *byte, inputLength int32, postfix *byte, model *byte, modelLength int32,
		output *byte, outputCapacity int32, outputLength *int32) int32
	cParseStream func(input *byte, inputLength int32, mode int32, config *byte, configLength int32,
		write uintptr, state uintptr, outputLength *int64, outputOffset *int64) int32
	cSplitOpen           func(input *byte, inputLength int32, mode int32, config *byte, configLength int32, session *int64) int32
	cSplitNext           func(session int64, resultSize *int32, resultOffset *int32, last *uint8) int32
	cMergeOpen           func(input *byte, inputLength int32, session *int64) int32
	cMergeOpenWithModels func(input *byte, inputLength int32, model *byte, modelLength int32, session *int64) int32
	cMergeNext           func(session int64, resultSize *int32) int32
	cSessionResult       func(session int64, buffer *byte, bufferSize int32) int32
	cSessionClose        func(session int64) int32
)

// bindV2 binds the 2.0.0 exports the library has and clears the rest.
func bindV2(handle uintptr) {
	functions := []struct {
		name string
		fptr any
	}{
		{"add_model", &cAddModel},
		{"remove_model", &cRemoveModel},
		{"clear_models", &cClearModels},
		{"count_models", &cCountModels},
		{"build_with_models", &cBuildWithModels},
		{"parse_stream", &cParseStream},
		{"split_open", &cSplitOpen},
		{"split_next", &cSplitNext},
		{"merge_open", &cMergeOpen},
		{"merge_open_with_models", &cMergeOpenWithModels},
		{"merge_next", &cMergeNext},
		{"session_result", &cSessionResult},
		{"session_close", &cSessionClose},
	}
	for _, f := range functions {
		symbol, err := lookupSymbol(handle, f.name)
		if err != nil || symbol == 0 {
			// Clear any binding left from a library loaded earlier.
			reflect.ValueOf(f.fptr).Elem().SetZero()
			continue
		}
		purego.RegisterFunc(f.fptr, symbol)
	}
}

// needs loads the library and reports an error when it doesn't export name (a library older than 2.0.0).
func needs(name string, bound bool) error {
	if err := ensure(); err != nil {
		return err
	}
	if !bound {
		return fmt.Errorf("%s needs ediFabric Native 2.0.0 or later; the loaded library is older", name)
	}
	return nil
}

// cString returns a NUL-terminated copy of s, or nil for "".
func cString(s string) *byte {
	if s == "" {
		return nil
	}
	return &append([]byte(s), 0)[0]
}

// ---------------------------------------------------------------------------
// Models by value
// ---------------------------------------------------------------------------

// AddModel adds a model (Native JSON) by value, as well as or instead of the map.
//
// key is a map key ("850", "850:004010", "837:005010X222A1:sender", ...). When it's "", the
// model is added under {transaction}:{version} and {transaction}:{model} of each of its
// messages. The model is copied; a key added already is replaced. A parse or split looks for
// its model in the models added first, then in the map. The error has code CodeModelIncorrect
// when the JSON isn't a model or has nothing to map it by.
func AddModel(model []byte, key string) error {
	if err := needs("add_model", cAddModel != nil); err != nil {
		return err
	}
	keyPtr, keyLength := buffer([]byte(key))
	modelPtr, modelLength := buffer(model)
	return Check(cAddModel(keyPtr, keyLength, modelPtr, modelLength), "add_model")
}

// RemoveModel removes the model added under key; the error has code CodeModelNotFound when there's none.
func RemoveModel(key string) error {
	if err := needs("remove_model", cRemoveModel != nil); err != nil {
		return err
	}
	keyPtr, keyLength := buffer([]byte(key))
	return Check(cRemoveModel(keyPtr, keyLength), "remove_model")
}

// ClearModels removes every model added with AddModel; the map stays.
func ClearModels() error {
	if err := needs("clear_models", cClearModels != nil); err != nil {
		return err
	}
	return Check(cClearModels(), "clear_models")
}

// CountModels returns the number of keys models were added under.
func CountModels() (int, error) {
	if err := needs("count_models", cCountModels != nil); err != nil {
		return 0, err
	}
	return int(cCountModels()), nil
}

// ---------------------------------------------------------------------------
// Build by the models
// ---------------------------------------------------------------------------

// BuildWithModels builds X12 EDI from JSON by the model of each transaction.
//
// The models are found as Parse finds them (SetMap, AddModel), from each transaction's ST
// and the GS and ISA it's in, or by model, a map's model name ("" for none). JSON with typed
// numbers (parsed with {"json": {"typed_numbers": true}}) must be built with this, not Build.
// postfix is appended after each segment terminator; "" for compact output.
func BuildWithModels(json []byte, postfix string, model string) ([]byte, error) {
	if err := needs("build_with_models", cBuildWithModels != nil); err != nil {
		return nil, err
	}
	inputPtr, inputLength := buffer(json)
	postfixPtr := cString(postfix)
	modelPtr, modelLength := buffer([]byte(model))
	return withGrowth(max(4096, len(json)), "build_with_models", func(output []byte, outputLength *int32) int32 {
		return cBuildWithModels(inputPtr, inputLength, postfixPtr, modelPtr, modelLength,
			&output[0], int32(len(output)), outputLength)
	})
}

// ---------------------------------------------------------------------------
// Streaming parse
// ---------------------------------------------------------------------------

// purego can create only a limited number of callbacks per process and never frees them, so
// one trampoline serves every ParseStream call, finding the writer by the state it's given.
var (
	writeCallbackOnce sync.Once
	writeCallback     uintptr
	streamsMu         sync.Mutex
	streams           = map[uintptr]*stream{}
	nextStream        uintptr
)

type stream struct {
	w   io.Writer
	err error
}

func writeBlock(data *byte, length uintptr, state uintptr) (rc uintptr) {
	streamsMu.Lock()
	s := streams[state]
	streamsMu.Unlock()
	if s == nil {
		return 1
	}
	// Never let a panic unwind into the native library.
	defer func() {
		if r := recover(); r != nil {
			s.err = fmt.Errorf("edifabricx12: the ParseStream writer panicked: %v", r)
			rc = 1
		}
	}()
	n := int(int32(length))
	if n > 0 {
		block := unsafe.Slice(data, n)
		if _, err := s.w.Write(block); err != nil {
			s.err = err
			return 1
		}
	}
	return 0
}

// ParseStream parses a whole interchange, writing the output to w as it's made, in blocks.
//
// Nothing is kept in memory, so large files can be written straight to a file or a response.
// The blocks are written during the call, on the calling goroutine; w must not keep a block
// after Write returns. length is the total bytes written; offset is, for ParseJSONValidate and
// ParseJSONValidateAck, the byte offset where the validation section begins. An error from w
// stops the parse and is returned as is.
func ParseStream(edi []byte, w io.Writer, mode ParseMode, config []byte) (length int64, offset int64, err error) {
	if err := needs("parse_stream", cParseStream != nil); err != nil {
		return 0, 0, err
	}
	if w == nil {
		return 0, 0, errors.New("w must not be nil")
	}
	writeCallbackOnce.Do(func() { writeCallback = purego.NewCallback(writeBlock) })

	s := &stream{w: w}
	streamsMu.Lock()
	nextStream++
	id := nextStream
	streams[id] = s
	streamsMu.Unlock()
	defer func() {
		streamsMu.Lock()
		delete(streams, id)
		streamsMu.Unlock()
	}()

	inputPtr, inputLength := buffer(edi)
	configPtr, configLength := buffer(config)
	rc := cParseStream(inputPtr, inputLength, int32(mode), configPtr, configLength,
		writeCallback, id, &length, &offset)
	if s.err != nil {
		return 0, 0, s.err
	}
	if err := Check(rc, "parse_stream"); err != nil {
		return 0, 0, err
	}
	return length, offset, nil
}

// ---------------------------------------------------------------------------
// Split and merge sessions
// ---------------------------------------------------------------------------

// ErrSessionClosed is returned when a closed session is used.
var ErrSessionClosed = errors.New("edifabricx12: the session is closed")

type session struct {
	handle  int64
	closed  bool
	cleanup runtime.Cleanup
}

func newSession(handle int64) session {
	return session{handle: handle}
}

func (s *session) result(size int) ([]byte, error) {
	result := make([]byte, size)
	ptr, _ := buffer(result)
	if err := Check(cSessionResult(s.handle, ptr, int32(size)), "session_result"); err != nil {
		return nil, err
	}
	return result, nil
}

// Close releases the session. Closing it again does nothing.
func (s *session) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	s.cleanup.Stop()
	rc := cSessionClose(s.handle)
	// ClearCache closes every session, so one already gone isn't an error.
	if rc == CodeSessionNotFound {
		return nil
	}
	return Check(rc, "session_close")
}

// Handle is the native session handle.
func (s *session) Handle() int64 { return s.handle }

// closeHandle releases a session that was never closed, when it's garbage collected.
func closeHandle(handle int64) {
	if cSessionClose != nil {
		cSessionClose(handle)
	}
}

// SplitSession is a split of its own, opened with OpenSplit. Use it from one goroutine at a
// time, and Close it when done.
type SplitSession struct{ session }

// MergeSession is a merge of its own, opened with OpenMerge or OpenMergeWithModels. Use it
// from one goroutine at a time, and Close it when done.
type MergeSession struct{ session }

// OpenSplit opens a split session. config must contain a split section with segment_id.
//
// Unlike StartSplit, any number of sessions can be open at once, on different goroutines.
func OpenSplit(edi []byte, mode ParseMode, config []byte) (*SplitSession, error) {
	if err := needs("split_open", cSplitOpen != nil); err != nil {
		return nil, err
	}
	inputPtr, inputLength := buffer(edi)
	configPtr, configLength := buffer(config)
	var handle int64
	if err := Check(cSplitOpen(inputPtr, inputLength, int32(mode), configPtr, configLength, &handle), "split_open"); err != nil {
		return nil, err
	}
	s := &SplitSession{newSession(handle)}
	s.cleanup = runtime.AddCleanup(s, closeHandle, handle)
	return s, nil
}

// Next advances one step. Payload is empty on steps without data.
func (s *SplitSession) Next() (SplitPart, error) {
	if s.closed {
		return SplitPart{}, ErrSessionClosed
	}
	var size, offset int32
	var last uint8
	if err := Check(cSplitNext(s.handle, &size, &offset, &last), "split_next"); err != nil {
		return SplitPart{}, err
	}
	part := SplitPart{Offset: int(offset), IsLast: last != 0}
	if size > 0 {
		payload, err := s.result(int(size))
		if err != nil {
			return SplitPart{}, err
		}
		part.Payload = payload
	}
	return part, nil
}

// All yields every payload to the last step. Iteration stops after the first error.
func (s *SplitSession) All() iter.Seq2[SplitPart, error] {
	return func(yield func(SplitPart, error) bool) {
		for {
			part, err := s.Next()
			if err != nil {
				yield(SplitPart{}, err)
				return
			}
			if len(part.Payload) > 0 && !yield(part, nil) {
				return
			}
			if part.IsLast {
				return
			}
		}
	}
}

// OpenMerge opens a merge session from a full interchange JSON document.
func OpenMerge(json []byte) (*MergeSession, error) {
	if err := needs("merge_open", cMergeOpen != nil); err != nil {
		return nil, err
	}
	ptr, length := buffer(json)
	var handle int64
	if err := Check(cMergeOpen(ptr, length, &handle), "merge_open"); err != nil {
		return nil, err
	}
	s := &MergeSession{newSession(handle)}
	s.cleanup = runtime.AddCleanup(s, closeHandle, handle)
	return s, nil
}

// OpenMergeWithModels opens a merge session that builds by the models, as BuildWithModels
// does. model is a map's model name, or "" to find each transaction's model.
func OpenMergeWithModels(json []byte, model string) (*MergeSession, error) {
	if err := needs("merge_open_with_models", cMergeOpenWithModels != nil); err != nil {
		return nil, err
	}
	ptr, length := buffer(json)
	modelPtr, modelLength := buffer([]byte(model))
	var handle int64
	if err := Check(cMergeOpenWithModels(ptr, length, modelPtr, modelLength, &handle), "merge_open_with_models"); err != nil {
		return nil, err
	}
	s := &MergeSession{newSession(handle)}
	s.cleanup = runtime.AddCleanup(s, closeHandle, handle)
	return s, nil
}

// Next returns the next segment, or nil at the end.
func (s *MergeSession) Next() ([]byte, error) {
	if s.closed {
		return nil, ErrSessionClosed
	}
	var size int32
	if err := Check(cMergeNext(s.handle, &size), "merge_next"); err != nil {
		return nil, err
	}
	if size == 0 {
		return nil, nil
	}
	return s.result(int(size))
}

// All yields every segment to the end. Iteration stops after the first error.
func (s *MergeSession) All() iter.Seq2[[]byte, error] {
	return func(yield func([]byte, error) bool) {
		for {
			segment, err := s.Next()
			if err != nil {
				yield(nil, err)
				return
			}
			if segment == nil || !yield(segment, nil) {
				return
			}
		}
	}
}
