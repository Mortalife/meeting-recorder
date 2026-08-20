package diar

import (
	"math"
	"sort"
)

// The speaker cache is a fixed-size summary of everyone heard so far. When it
// overflows, frames are not simply dropped oldest-first -- that would forget a
// speaker who spoke early and returns later. Instead every cached frame is
// scored for how cleanly it identifies a single speaker, and the cache is
// rebuilt from the best frames, with a fixed quota per speaker so a talkative
// participant cannot evict a quiet one.

// compressCache rebuilds the speaker cache down to spkcacheLen rows.
func (d *Diariser) compressCache() {
	if d.spkcachePreds == nil {
		return
	}
	cachePreds := *d.spkcachePreds
	frames := d.spkcache.rows

	perSpeaker := d.spkcacheLen / Speakers
	if perSpeaker <= silenceFramesPerSpeaker {
		// Too small to divide up: fall back to keeping the oldest frames.
		d.spkcache = concatRows(newMatrix(0, embedDim), d.spkcache.rowsFrom(0, d.spkcacheLen))
		truncated := concatRows(newMatrix(0, Speakers), cachePreds.rowsFrom(0, d.spkcacheLen))
		d.spkcachePreds = &truncated
		return
	}

	speechPerSpeaker := perSpeaker - silenceFramesPerSpeaker
	scores := logPredScores(cachePreds)
	disableLowScores(cachePreds, scores, int(float32(speechPerSpeaker)*minPosScoresRate))
	boostTopK(scores, int(float32(speechPerSpeaker)*strongBoostRate), 2.0)
	boostTopK(scores, int(float32(speechPerSpeaker)*weakBoostRate), 1.0)

	// Append sentinel rows scoring +Inf for every speaker. They are always
	// selected, and because their index falls beyond the real frames they
	// resolve to the silence embedding -- which is how each speaker ends up
	// with its silence quota without special-casing the selection.
	padded := newMatrix(frames+silenceFramesPerSpeaker, Speakers)
	copy(padded.data, scores.data)
	for t := frames; t < padded.rows; t++ {
		for s := 0; s < Speakers; s++ {
			padded.set(t, s, float32(math.Inf(1)))
		}
	}

	indices, disabled := d.topKFrames(padded, frames)
	d.gatherCache(indices, disabled)
}

// logPredScores rates each (frame, speaker) pair by how much more likely it is
// that this speaker alone is talking than that anyone else is. Frames where
// two speakers overlap score badly, which is what we want in a cache meant to
// characterise individual voices.
func logPredScores(preds matrix) matrix {
	scores := newMatrix(preds.rows, Speakers)
	for t := 0; t < preds.rows; t++ {
		var sumLogNot float32
		for s := 0; s < Speakers; s++ {
			p := max(preds.at(t, s), predScoreFloor)
			sumLogNot += logf(max(1-p, predScoreFloor))
		}
		for s := 0; s < Speakers; s++ {
			p := max(preds.at(t, s), predScoreFloor)
			logNot := logf(max(1-p, predScoreFloor))
			scores.set(t, s, logf(p)-logNot+sumLogNot-logf(0.5))
		}
	}
	return scores
}

// disableLowScores removes frames that are not speech for a speaker, and
// mediocre frames for speakers that already have enough good ones. A speaker
// heard only briefly keeps its weak frames rather than being erased.
func disableLowScores(preds, scores matrix, minPositive int) {
	var positive [Speakers]int
	for t := 0; t < scores.rows; t++ {
		for s := 0; s < Speakers; s++ {
			if scores.at(t, s) > 0 {
				positive[s]++
			}
		}
	}
	negInf := float32(math.Inf(-1))
	for t := 0; t < preds.rows; t++ {
		for s := 0; s < Speakers; s++ {
			switch {
			case preds.at(t, s) <= 0.5:
				scores.set(t, s, negInf)
			case scores.at(t, s) <= 0 && positive[s] >= minPositive:
				scores.set(t, s, negInf)
			}
		}
	}
}

// boostTopK lifts each speaker's best n frames, so the global selection that
// follows keeps a spread across speakers instead of filling up with whoever
// the model happened to be most confident about.
func boostTopK(scores matrix, n int, scale float32) {
	if n <= 0 {
		return
	}
	order := make([]int, scores.rows)
	for s := 0; s < Speakers; s++ {
		for i := range order {
			order[i] = i
		}
		spk := s
		sort.SliceStable(order, func(a, b int) bool {
			return scores.at(order[a], spk) > scores.at(order[b], spk)
		})
		for i := 0; i < n && i < len(order); i++ {
			t := order[i]
			if !math.IsInf(float64(scores.at(t, spk)), -1) {
				scores.set(t, spk, scores.at(t, spk)-scale*logf(0.5))
			}
		}
	}
}

// topKFrames picks the spkcacheLen highest-scoring (speaker, frame) pairs and
// returns them in frame order. Pairs that were disabled, or that landed on a
// sentinel row, come back marked so the caller substitutes silence.
func (d *Diariser) topKFrames(scores matrix, realFrames int) ([]int, []bool) {
	rows := scores.rows

	// Rank over the flattened (speaker, frame) grid so each speaker's boosted
	// frames compete on equal terms.
	flat := make([]int, rows*Speakers)
	for s := 0; s < Speakers; s++ {
		for t := 0; t < rows; t++ {
			flat[s*rows+t] = s*rows + t
		}
	}
	sort.SliceStable(flat, func(a, b int) bool {
		x, y := flat[a], flat[b]
		return scores.at(x%rows, x/rows) > scores.at(y%rows, y/rows)
	})

	selected := make([]int, 0, d.spkcacheLen)
	for i := 0; i < d.spkcacheLen && i < len(flat); i++ {
		idx := flat[i]
		if math.IsInf(float64(scores.at(idx%rows, idx/rows)), -1) {
			idx = disabledFrameRank
		}
		selected = append(selected, idx)
	}
	// Restoring chronological order keeps the cache in arrival order, which is
	// what makes speaker indices correspond to order of first appearance.
	sort.Ints(selected)

	indices := make([]int, d.spkcacheLen)
	disabled := make([]bool, d.spkcacheLen)
	for i, idx := range selected {
		frame := idx % rows
		if idx == disabledFrameRank || frame >= realFrames {
			disabled[i] = true
			continue
		}
		indices[i] = frame
	}
	return indices, disabled
}

// gatherCache rebuilds the cache from the selected frames.
func (d *Diariser) gatherCache(indices []int, disabled []bool) {
	embs := newMatrix(d.spkcacheLen, embedDim)
	preds := newMatrix(d.spkcacheLen, Speakers)
	cachePreds := *d.spkcachePreds

	for i := 0; i < d.spkcacheLen && i < len(indices); i++ {
		if disabled[i] {
			copy(embs.row(i), d.meanSilence)
			continue // predictions stay zero: silence belongs to nobody
		}
		if idx := indices[i]; idx < d.spkcache.rows {
			copy(embs.row(i), d.spkcache.row(idx))
			copy(preds.row(i), cachePreds.row(idx))
		}
	}
	d.spkcache = embs
	d.spkcachePreds = &preds
}
