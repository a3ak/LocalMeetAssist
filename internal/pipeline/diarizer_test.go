package pipeline

import (
	"math"
	"testing"

	"localmeetassist/internal/config"
)

func TestClusterThresholdIsCosineDistance(t *testing.T) {
	// Unit vectors with cosine similarity 0.5 have distance 0.5. Keep
	// them in separate windows so the cannot-link constraint does not apply.
	observations := []speakerObservation{
		{window: 0, embedding: []float32{1, 0}, valid: true},
		{window: 1, embedding: []float32{0.5, float32(math.Sqrt(0.75))}, valid: true},
	}
	for _, tc := range []struct {
		name      string
		threshold float64
		merged    bool
	}{
		{name: "lower distance keeps speakers separate", threshold: 0.45},
		{name: "equal distance merges", threshold: 0.50, merged: true},
		{name: "higher distance merges more", threshold: 0.60, merged: true},
		{name: "default prefers separation", threshold: config.Defaults().Diarization.ClusterThreshold},
	} {
		t.Run(tc.name, func(t *testing.T) {
			labels := clusterSpeakerEmbeddings(observations, 0, tc.threshold)
			if labels[0] < 0 || labels[1] < 0 {
				t.Fatalf("valid observations must have labels: %v", labels)
			}
			if merged := labels[0] == labels[1]; merged != tc.merged {
				t.Fatalf("threshold %v: labels = %v, want merged=%v", tc.threshold, labels, tc.merged)
			}
		})
	}
}

func TestClusterDefaultStillMergesSimilarVoices(t *testing.T) {
	observations := []speakerObservation{
		{window: 0, embedding: []float32{1, 0}, valid: true},
		{window: 1, embedding: []float32{0.8, 0.6}, valid: true},
	}
	labels := clusterSpeakerEmbeddings(observations, 0, config.Defaults().Diarization.ClusterThreshold)
	if labels[0] < 0 || labels[0] != labels[1] {
		t.Fatalf("default should still merge similar voices (distance 0.2): %v", labels)
	}
}

func TestClusterRequestedCountOverridesDistanceThreshold(t *testing.T) {
	observations := []speakerObservation{
		{window: 0, embedding: []float32{1, 0}, valid: true},
		{window: 1, embedding: []float32{0, 1}, valid: true},
	}
	labels := clusterSpeakerEmbeddings(observations, 1, config.Defaults().Diarization.ClusterThreshold)
	if labels[0] < 0 || labels[0] != labels[1] {
		t.Fatalf("requested count should override distance threshold: %v", labels)
	}

	observations[1].window = 0
	labels = clusterSpeakerEmbeddings(observations, 1, config.Defaults().Diarization.ClusterThreshold)
	if labels[0] < 0 || labels[1] < 0 || labels[0] == labels[1] {
		t.Fatalf("requested count must not override same-window cannot-link: %v", labels)
	}
}
