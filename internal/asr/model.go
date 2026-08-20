// Package asr wraps the Parakeet TDT 0.6b v3 ONNX graphs (mel preprocessor,
// Conformer encoder, and RNN-T decoder/joint) behind a single Transcribe call.
package asr

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	ort "github.com/yalue/onnxruntime_go"
)

const (
	// SampleRate is the rate every waveform handed to Transcribe must use.
	SampleRate = 16000

	featureBins  = 128  // mel bins produced by nemo128.onnx
	encoderDim   = 1024 // Conformer encoder width
	stateLayers  = 2    // prediction-network LSTM layers
	stateWidth   = 640  // prediction-network hidden size
	durationBins = 5    // TDT duration head: skip 0..4 encoder frames

	// FrameStride is the audio covered by one encoder frame: a 10 ms mel hop
	// times the encoder's subsampling factor of 8.
	FrameStride = 80 * time.Millisecond

	// maxSymbolsPerFrame bounds the inner emission loop so a degenerate model
	// state cannot spin forever on one frame.
	maxSymbolsPerFrame = 10

	// minSamples is the shortest waveform the subsampling stack accepts.
	minSamples = SampleRate / 10
)

// Result is a decoded utterance.
type Result struct {
	Text string
	// Duration is the audio length the decoder consumed.
	Duration time.Duration
}

// Model holds the three ONNX sessions plus the reusable decoder tensors.
// It is safe for concurrent use; calls are serialised internally.
type Model struct {
	pre   *ort.DynamicAdvancedSession
	enc   *ort.DynamicAdvancedSession
	dec   *ort.DynamicAdvancedSession
	vocab *Vocab

	mu sync.Mutex
	rt *decoderTensors
}

// decoderTensors are preallocated once and rewritten in place: the greedy loop
// runs the decoder/joint once per emitted symbol, so per-step allocation would
// dominate the runtime.
type decoderTensors struct {
	encFrame  *ort.Tensor[float32] // [1, encoderDim, 1]
	targets   *ort.Tensor[int32]   // [1, 1]
	targetLen *ort.Tensor[int32]   // [1]
	inState1  *ort.Tensor[float32] // [stateLayers, 1, stateWidth]
	inState2  *ort.Tensor[float32]
	logits    *ort.Tensor[float32] // [1, 1, 1, vocab+durationBins]
	outState1 *ort.Tensor[float32]
	outState2 *ort.Tensor[float32]
}

// ModelFiles names the artifacts inside a model directory.
var ModelFiles = []string{
	"nemo128.onnx",
	"encoder-model.int8.onnx",
	"decoder_joint-model.int8.onnx",
	"vocab.txt",
}

// Open loads the model from dir. InitRuntime must have been called first.
func Open(dir string, threads int) (m *Model, err error) {
	vocab, err := LoadVocab(filepath.Join(dir, "vocab.txt"))
	if err != nil {
		return nil, err
	}

	opts, err := ort.NewSessionOptions()
	if err != nil {
		return nil, fmt.Errorf("session options: %w", err)
	}
	defer opts.Destroy()
	if threads > 0 {
		if err := opts.SetIntraOpNumThreads(threads); err != nil {
			return nil, fmt.Errorf("set intra-op threads: %w", err)
		}
	}

	m = &Model{vocab: vocab}
	defer func() {
		if err != nil {
			m.Close()
		}
	}()

	if m.pre, err = ort.NewDynamicAdvancedSession(
		filepath.Join(dir, "nemo128.onnx"),
		[]string{"waveforms", "waveforms_lens"},
		[]string{"features", "features_lens"}, opts); err != nil {
		return nil, fmt.Errorf("load preprocessor: %w", err)
	}
	if m.enc, err = ort.NewDynamicAdvancedSession(
		filepath.Join(dir, "encoder-model.int8.onnx"),
		[]string{"audio_signal", "length"},
		[]string{"outputs", "encoded_lengths"}, opts); err != nil {
		return nil, fmt.Errorf("load encoder: %w", err)
	}
	if m.dec, err = ort.NewDynamicAdvancedSession(
		filepath.Join(dir, "decoder_joint-model.int8.onnx"),
		[]string{"encoder_outputs", "targets", "target_length", "input_states_1", "input_states_2"},
		[]string{"outputs", "output_states_1", "output_states_2"}, opts); err != nil {
		return nil, fmt.Errorf("load decoder: %w", err)
	}
	if m.rt, err = newDecoderTensors(vocab.Size()); err != nil {
		return nil, err
	}
	return m, nil
}

func newDecoderTensors(vocabSize int) (*decoderTensors, error) {
	rt := &decoderTensors{}
	stateShape := ort.NewShape(stateLayers, 1, stateWidth)
	var err error
	alloc := func(dst **ort.Tensor[float32], shape ort.Shape) {
		if err != nil {
			return
		}
		*dst, err = ort.NewEmptyTensor[float32](shape)
	}
	alloc(&rt.encFrame, ort.NewShape(1, encoderDim, 1))
	alloc(&rt.inState1, stateShape)
	alloc(&rt.inState2, stateShape)
	alloc(&rt.outState1, stateShape)
	alloc(&rt.outState2, stateShape)
	alloc(&rt.logits, ort.NewShape(1, 1, 1, int64(vocabSize+durationBins)))
	if err == nil {
		rt.targets, err = ort.NewEmptyTensor[int32](ort.NewShape(1, 1))
	}
	if err == nil {
		rt.targetLen, err = ort.NewTensor(ort.NewShape(1), []int32{1})
	}
	if err != nil {
		rt.destroy()
		return nil, fmt.Errorf("allocate decoder tensors: %w", err)
	}
	return rt, nil
}

func (rt *decoderTensors) destroy() {
	if rt == nil {
		return
	}
	// A failed partial allocation leaves some fields nil.
	for _, t := range []*ort.Tensor[float32]{
		rt.encFrame, rt.inState1, rt.inState2,
		rt.logits, rt.outState1, rt.outState2,
	} {
		if t != nil {
			t.Destroy()
		}
	}
	for _, t := range []*ort.Tensor[int32]{rt.targets, rt.targetLen} {
		if t != nil {
			t.Destroy()
		}
	}
}

// Close releases every ONNX resource held by the model.
func (m *Model) Close() {
	if m == nil {
		return
	}
	m.rt.destroy()
	m.rt = nil
	for _, s := range []*ort.DynamicAdvancedSession{m.pre, m.enc, m.dec} {
		if s != nil {
			s.Destroy()
		}
	}
	m.pre, m.enc, m.dec = nil, nil, nil
}

// Transcribe decodes one utterance of 16 kHz mono float32 PCM.
// Waveforms shorter than 100 ms yield an empty result rather than an error.
func (m *Model) Transcribe(pcm []float32) (Result, error) {
	audioLen := time.Duration(len(pcm)) * time.Second / SampleRate
	if len(pcm) < minSamples {
		return Result{Duration: audioLen}, nil
	}
	if m.pre == nil {
		return Result{}, errors.New("asr: model is closed")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	features, featureLen, err := m.preprocess(pcm)
	if err != nil {
		return Result{}, err
	}
	defer features.Destroy()
	defer featureLen.Destroy()

	encoded, frames, err := m.encode(features, featureLen)
	if err != nil {
		return Result{}, err
	}
	defer encoded.Destroy()

	tokens, err := m.decodeGreedy(encoded.GetData(), frames)
	if err != nil {
		return Result{}, err
	}
	return Result{Text: m.vocab.Decode(tokens), Duration: audioLen}, nil
}

func (m *Model) preprocess(pcm []float32) (*ort.Tensor[float32], *ort.Tensor[int64], error) {
	waveform, err := ort.NewTensor(ort.NewShape(1, int64(len(pcm))), pcm)
	if err != nil {
		return nil, nil, fmt.Errorf("waveform tensor: %w", err)
	}
	defer waveform.Destroy()
	waveformLen, err := ort.NewTensor(ort.NewShape(1), []int64{int64(len(pcm))})
	if err != nil {
		return nil, nil, fmt.Errorf("waveform length tensor: %w", err)
	}
	defer waveformLen.Destroy()

	outputs := []ort.Value{nil, nil}
	if err := m.pre.Run([]ort.Value{waveform, waveformLen}, outputs); err != nil {
		return nil, nil, fmt.Errorf("preprocessor: %w", err)
	}
	features, ok := outputs[0].(*ort.Tensor[float32])
	if !ok {
		destroyAll(outputs)
		return nil, nil, errors.New("preprocessor: unexpected features type")
	}
	featureLen, ok := outputs[1].(*ort.Tensor[int64])
	if !ok {
		destroyAll(outputs)
		return nil, nil, errors.New("preprocessor: unexpected features_lens type")
	}
	return features, featureLen, nil
}

// encode returns the encoder output tensor, still laid out as
// [1, encoderDim, frames], plus the number of valid frames.
func (m *Model) encode(features *ort.Tensor[float32], featureLen *ort.Tensor[int64]) (*ort.Tensor[float32], int, error) {
	outputs := []ort.Value{nil, nil}
	if err := m.enc.Run([]ort.Value{features, featureLen}, outputs); err != nil {
		return nil, 0, fmt.Errorf("encoder: %w", err)
	}
	encoded, ok := outputs[0].(*ort.Tensor[float32])
	if !ok {
		destroyAll(outputs)
		return nil, 0, errors.New("encoder: unexpected outputs type")
	}
	lengths, ok := outputs[1].(*ort.Tensor[int64])
	if !ok {
		destroyAll(outputs)
		return nil, 0, errors.New("encoder: unexpected encoded_lengths type")
	}
	defer lengths.Destroy()

	shape := encoded.GetShape()
	if len(shape) != 3 || shape[1] != encoderDim {
		encoded.Destroy()
		return nil, 0, fmt.Errorf("encoder: unexpected output shape %v", shape)
	}
	frames := int(lengths.GetData()[0])
	if padded := int(shape[2]); frames > padded {
		frames = padded
	}
	return encoded, frames, nil
}

// decodeGreedy runs the TDT greedy search. Unlike plain RNN-T, the joint
// network emits a duration alongside each symbol, letting the loop skip ahead
// several encoder frames at once.
func (m *Model) decodeGreedy(encoded []float32, frames int) ([]int, error) {
	rt := m.rt
	blank := m.vocab.BlankID()
	vocabSize := m.vocab.Size()
	stride := frames // row stride of the [encoderDim, frames] slab

	clear(rt.inState1.GetData())
	clear(rt.inState2.GetData())

	var tokens []int
	frame := 0
	emitted := 0
	for frame < frames {
		// Gather column `frame` out of the channel-major encoder output.
		dst := rt.encFrame.GetData()
		for d := 0; d < encoderDim; d++ {
			dst[d] = encoded[d*stride+frame]
		}

		last := int32(blank)
		if n := len(tokens); n > 0 {
			last = int32(tokens[n-1])
		}
		rt.targets.GetData()[0] = last

		if err := m.dec.Run(
			[]ort.Value{rt.encFrame, rt.targets, rt.targetLen, rt.inState1, rt.inState2},
			[]ort.Value{rt.logits, rt.outState1, rt.outState2},
		); err != nil {
			return nil, fmt.Errorf("decoder at frame %d: %w", frame, err)
		}

		logits := rt.logits.GetData()
		token := argmax(logits[:vocabSize])
		// The duration head is a separate softmax over skips of 0..4 frames,
		// so its argmax index is the skip length itself.
		skip := argmax(logits[vocabSize : vocabSize+durationBins])

		if token != blank {
			// Only an emitted symbol advances the prediction network.
			copy(rt.inState1.GetData(), rt.outState1.GetData())
			copy(rt.inState2.GetData(), rt.outState2.GetData())
			tokens = append(tokens, token)
			emitted++
		}

		switch {
		case skip > 0:
			frame += skip
			emitted = 0
		case token == blank || emitted == maxSymbolsPerFrame:
			// A zero-duration blank would otherwise stall the loop.
			frame++
			emitted = 0
		}
	}
	return tokens, nil
}

func argmax(v []float32) int {
	best := 0
	for i := 1; i < len(v); i++ {
		if v[i] > v[best] {
			best = i
		}
	}
	return best
}

func destroyAll(values []ort.Value) {
	for _, v := range values {
		if v != nil {
			v.Destroy()
		}
	}
}
