package diar

import (
	"fmt"
	"math"
	"sync"
	"time"

	ort "github.com/yalue/onnxruntime_go"

	"meeting-recorder/internal/mel"
)

// ModelFile is the artifact Open expects to find in the model directory.
const ModelFile = "sortformer.onnx"

// Streaming geometry. These are read from the model's metadata at load time;
// the constants are the fallback for an export that omits them.
const (
	defaultChunkLen     = 124 // output frames per step, ~9.9 s
	defaultFIFOLen      = 124
	defaultSpkcacheLen  = 188
	defaultRightContext = 1
)

// Speaker cache compression parameters, from NeMo's sortformer_modules.py.
const (
	// silenceFramesPerSpeaker reserves slots that hold the running mean
	// silence embedding, giving the model a stable reference for "nobody is
	// talking" rather than forcing every slot to hold speech.
	silenceFramesPerSpeaker = 3
	// predScoreFloor clamps probabilities before taking logs, so a frame the
	// model is certain about cannot dominate the ranking outright.
	predScoreFloor    = 0.25
	strongBoostRate   = 0.75
	weakBoostRate     = 1.5
	minPosScoresRate  = 0.5
	silenceThreshold  = 0.2
	disabledFrameRank = math.MaxInt32
)

// Diariser runs streaming Sortformer inference over one audio stream. It holds
// per-stream state, so a separate instance is needed per source.
type Diariser struct {
	mu      sync.Mutex
	session *ort.DynamicAdvancedSession
	front   *mel.Frontend
	cfg     Config

	chunkLen     int
	fifoLen      int
	spkcacheLen  int
	rightContext int

	// Streaming state, mirroring NeMo's. spkcachePreds is nil until the cache
	// first overflows, which is when predictions for it are first needed.
	spkcache      matrix
	spkcachePreds *matrix
	fifo          matrix
	fifoPreds     matrix
	meanSilence   []float32
	silenceFrames int

	buffer  []float32
	elapsed time.Duration
}

// Open loads the model. threads bounds the runtime's intra-op parallelism, so
// diarisation can be told to leave cores for the recogniser.
func Open(path string, threads int, cfg Config) (*Diariser, error) {
	opts, err := ort.NewSessionOptions()
	if err != nil {
		return nil, fmt.Errorf("session options: %w", err)
	}
	defer opts.Destroy()
	if threads > 0 {
		if err := opts.SetIntraOpNumThreads(threads); err != nil {
			return nil, fmt.Errorf("set threads: %w", err)
		}
	}

	session, err := ort.NewDynamicAdvancedSession(path,
		[]string{"chunk", "chunk_lengths", "spkcache", "spkcache_lengths", "fifo", "fifo_lengths"},
		[]string{"spkcache_fifo_chunk_preds", "chunk_pre_encode_embs", "chunk_pre_encode_lengths"},
		opts)
	if err != nil {
		return nil, fmt.Errorf("load diariser: %w", err)
	}

	d := &Diariser{
		session:      session,
		front:        mel.New(),
		cfg:          cfg,
		chunkLen:     defaultChunkLen,
		fifoLen:      defaultFIFOLen,
		spkcacheLen:  defaultSpkcacheLen,
		rightContext: defaultRightContext,
	}
	d.readGeometry(path)
	d.Reset()
	return d, nil
}

// readGeometry prefers the streaming sizes recorded in the model file over the
// compiled-in defaults, so a re-export with different geometry still works.
// A model without metadata is not an error; the defaults match the published
// export.
func (d *Diariser) readGeometry(path string) {
	meta, err := ort.GetModelMetadata(path)
	if err != nil {
		return
	}
	defer meta.Destroy()

	for _, field := range []struct {
		key string
		dst *int
	}{
		{"chunk_len", &d.chunkLen},
		{"fifo_len", &d.fifoLen},
		{"spkcache_len", &d.spkcacheLen},
		{"right_context", &d.rightContext},
	} {
		value, found, err := meta.LookupCustomMetadataMap(field.key)
		if err != nil || !found {
			continue
		}
		var n int
		if _, err := fmt.Sscanf(value, "%d", &n); err == nil && n > 0 {
			*field.dst = n
		}
	}
}

// Processed reports how much audio has been through the model. Turns are only
// known up to this point, so a caller waiting on diarisation before acting on
// a stretch of audio should wait for Processed to pass its end.
func (d *Diariser) Processed() time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.elapsed
}

// Latency is how far behind live the diariser's output runs: it cannot label a
// speaker turn until the chunk containing it has been completed.
func (d *Diariser) Latency() time.Duration {
	return time.Duration(d.chunkLen+d.rightContext) * FrameStride
}

// Reset clears all streaming state, readying the diariser for a new stream.
func (d *Diariser) Reset() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reset()
}

func (d *Diariser) reset() {
	d.spkcache = newMatrix(0, embedDim)
	d.spkcachePreds = nil
	d.fifo = newMatrix(0, embedDim)
	d.fifoPreds = newMatrix(0, Speakers)
	d.meanSilence = make([]float32, embedDim)
	d.silenceFrames = 0
	d.buffer = d.buffer[:0]
	d.elapsed = 0
}

// Close releases the session.
func (d *Diariser) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.session != nil {
		d.session.Destroy()
		d.session = nil
	}
}

// Feed accepts 16 kHz mono audio and returns any speaker turns that became
// final as a result. Timestamps are relative to the start of the stream.
// Audio is buffered until a whole chunk is available, so most calls return
// nothing.
func (d *Diariser) Feed(pcm []float32) ([]Segment, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.buffer = append(d.buffer, pcm...)

	feedFrames := (d.chunkLen + d.rightContext) * subsampling
	feedSamples := feedFrames * mel.HopSize
	strideSamples := d.chunkLen * subsampling * mel.HopSize

	var out []Segment
	for len(d.buffer) >= feedSamples {
		segments, err := d.step(d.buffer[:feedSamples], feedFrames, time.Duration(d.chunkLen)*FrameStride)
		if err != nil {
			return nil, err
		}
		out = append(out, segments...)

		// Advance by one chunk, leaving the right-context tail in place so the
		// next step still sees it as lookahead.
		d.buffer = append(d.buffer[:0], d.buffer[strideSamples:]...)
		d.elapsed += time.Duration(d.chunkLen) * FrameStride
	}
	return out, nil
}

// Flush processes whatever audio remains buffered at the end of a stream,
// zero-padding it up to a full chunk.
func (d *Diariser) Flush() ([]Segment, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if len(d.buffer) == 0 {
		return nil, nil
	}
	remaining := len(d.buffer)
	feedFrames := (d.chunkLen + d.rightContext) * subsampling

	segments, err := d.step(d.buffer, feedFrames,
		time.Duration(remaining)*time.Second/time.Duration(mel.SampleRate))
	if err != nil {
		return nil, err
	}
	d.buffer = d.buffer[:0]
	d.elapsed += time.Duration(remaining) * time.Second / time.Duration(mel.SampleRate)
	return segments, nil
}

// step runs one streaming inference over pcm and converts the resulting chunk
// predictions into absolute-time segments, clipped to limit.
func (d *Diariser) step(pcm []float32, feedFrames int, limit time.Duration) ([]Segment, error) {
	features := d.front.Compute(pcm)
	available := len(features) / mel.Bins

	// Centred STFT yields one frame more than the chunk needs, so the common
	// case is a plain truncation; a short final chunk is zero-padded instead.
	validFrames := min(available, feedFrames)
	chunk := make([]float32, feedFrames*mel.Bins)
	copy(chunk, features[:validFrames*mel.Bins])

	preds, err := d.streamingUpdate(chunk, feedFrames, validFrames)
	if err != nil {
		return nil, err
	}

	segments := d.cfg.binarize(medianFilter(preds, d.cfg.MedianWindow))
	kept := segments[:0]
	for _, seg := range segments {
		seg.Start += d.elapsed
		seg.End = min(seg.End+d.elapsed, d.elapsed+limit)
		if seg.End > seg.Start {
			kept = append(kept, seg)
		}
	}
	return kept, nil
}

// streamingUpdate runs the graph and folds the result back into the speaker
// cache and FIFO. It returns the predictions for the current chunk only.
func (d *Diariser) streamingUpdate(chunk []float32, feedFrames, validFrames int) (matrix, error) {
	cacheRows, fifoRows := d.spkcache.rows, d.fifo.rows

	preds, embs, err := d.run(chunk, feedFrames, validFrames, cacheRows, fifoRows)
	if err != nil {
		return matrix{}, err
	}

	// The right-context frame took part in attention -- that is the point of
	// it -- but it belongs to the next chunk, so it is dropped here.
	keep := min(d.chunkLen, ceilDiv(validFrames, subsampling))
	fifoPreds := preds.rowsFrom(cacheRows, cacheRows+fifoRows)
	chunkPreds := preds.rowsFrom(cacheRows+fifoRows, cacheRows+fifoRows+keep)
	chunkEmbs := embs.rowsFrom(0, keep)

	d.fifo = concatRows(d.fifo, chunkEmbs)
	d.fifoPreds = concatRows(fifoPreds, chunkPreds)

	if d.fifo.rows > d.fifoLen {
		d.evictToCache(preds, cacheRows, fifoRows, validFrames)
	}

	// chunkPreds views storage owned by preds; copy it out before returning.
	return concatRows(newMatrix(0, Speakers), chunkPreds), nil
}

// evictToCache moves the oldest FIFO frames into the speaker cache, updating
// the silence profile on the way and compressing the cache if it overflows.
func (d *Diariser) evictToCache(preds matrix, cacheRows, fifoRows, validFrames int) {
	popLen := max(d.chunkLen, ceilDiv(validFrames, subsampling)-d.fifoLen+fifoRows)
	popLen = min(popLen, d.fifo.rows)
	if popLen <= 0 {
		return
	}

	popEmbs := d.fifo.rowsFrom(0, popLen)
	popPreds := d.fifoPreds.rowsFrom(0, popLen)
	d.updateSilenceProfile(popEmbs, popPreds)

	d.spkcache = concatRows(d.spkcache, popEmbs)
	if d.spkcachePreds != nil {
		merged := concatRows(*d.spkcachePreds, popPreds)
		d.spkcachePreds = &merged
	}

	d.fifo = concatRows(newMatrix(0, embedDim), d.fifo.rowsFrom(popLen, d.fifo.rows))
	d.fifoPreds = concatRows(newMatrix(0, Speakers), d.fifoPreds.rowsFrom(popLen, d.fifoPreds.rows))

	if d.spkcache.rows <= d.spkcacheLen {
		return
	}
	if d.spkcachePreds == nil {
		// First overflow: the cache has been carried since the stream began
		// without predictions attached. The model just scored those very
		// frames, so recover them from this step's output.
		merged := concatRows(preds.rowsFrom(0, cacheRows), popPreds)
		d.spkcachePreds = &merged
	}
	d.compressCache()
}

// updateSilenceProfile folds frames where nobody is speaking into a running
// mean embedding, used to fill unused speaker cache slots.
func (d *Diariser) updateSilenceProfile(embs, preds matrix) {
	for t := 0; t < preds.rows && t < embs.rows; t++ {
		var total float32
		for s := 0; s < preds.cols; s++ {
			total += preds.at(t, s)
		}
		if total >= silenceThreshold {
			continue
		}
		d.silenceFrames++
		emb := embs.row(t)
		scale := 1 / float32(d.silenceFrames)
		for i := range d.meanSilence {
			d.meanSilence[i] += (emb[i] - d.meanSilence[i]) * scale
		}
	}
}

// run executes one forward pass.
func (d *Diariser) run(chunk []float32, feedFrames, validFrames, cacheRows, fifoRows int) (matrix, matrix, error) {
	chunkT, err := ort.NewTensor(ort.NewShape(1, int64(feedFrames), int64(mel.Bins)), chunk)
	if err != nil {
		return matrix{}, matrix{}, err
	}
	defer chunkT.Destroy()

	cacheT, err := ort.NewTensor(ort.NewShape(1, int64(cacheRows), embedDim), d.spkcache.data)
	if err != nil {
		return matrix{}, matrix{}, err
	}
	defer cacheT.Destroy()

	fifoT, err := ort.NewTensor(ort.NewShape(1, int64(fifoRows), embedDim), d.fifo.data)
	if err != nil {
		return matrix{}, matrix{}, err
	}
	defer fifoT.Destroy()

	lengths := make([]*ort.Tensor[int64], 0, 3)
	defer func() {
		for _, t := range lengths {
			t.Destroy()
		}
	}()
	newLength := func(v int) (*ort.Tensor[int64], error) {
		t, err := ort.NewTensor(ort.NewShape(1), []int64{int64(v)})
		if err != nil {
			return nil, err
		}
		lengths = append(lengths, t)
		return t, nil
	}
	chunkLenT, err := newLength(validFrames)
	if err != nil {
		return matrix{}, matrix{}, err
	}
	cacheLenT, err := newLength(cacheRows)
	if err != nil {
		return matrix{}, matrix{}, err
	}
	fifoLenT, err := newLength(fifoRows)
	if err != nil {
		return matrix{}, matrix{}, err
	}

	outputs := make([]ort.Value, 3)
	if err := d.session.Run(
		[]ort.Value{chunkT, chunkLenT, cacheT, cacheLenT, fifoT, fifoLenT},
		outputs,
	); err != nil {
		return matrix{}, matrix{}, fmt.Errorf("diariser inference: %w", err)
	}
	defer func() {
		for _, out := range outputs {
			if out != nil {
				out.Destroy()
			}
		}
	}()

	preds, err := toMatrix(outputs[0], Speakers)
	if err != nil {
		return matrix{}, matrix{}, fmt.Errorf("predictions: %w", err)
	}
	embs, err := toMatrix(outputs[1], embedDim)
	if err != nil {
		return matrix{}, matrix{}, fmt.Errorf("embeddings: %w", err)
	}
	return preds, embs, nil
}

// toMatrix copies a (1, T, cols) tensor into an owned matrix. The copy matters:
// the tensor is destroyed when the run returns.
func toMatrix(value ort.Value, cols int) (matrix, error) {
	tensor, ok := value.(*ort.Tensor[float32])
	if !ok {
		return matrix{}, fmt.Errorf("unexpected tensor type %T", value)
	}
	shape := tensor.GetShape()
	if len(shape) != 3 || shape[2] != int64(cols) {
		return matrix{}, fmt.Errorf("unexpected shape %v, want [1 T %d]", shape, cols)
	}
	out := newMatrix(int(shape[1]), cols)
	copy(out.data, tensor.GetData())
	return out, nil
}

func ceilDiv(a, b int) int { return (a + b - 1) / b }
