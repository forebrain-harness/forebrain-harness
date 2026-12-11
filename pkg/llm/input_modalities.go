package llm

import (
	"encoding/json"
	"sort"
	"strings"
)

// Modality names one kind of input a model may take: the spellings a catalog
// row's modalities.input and a vendor listing's input_modalities use, so a
// value either side names reads without translation.
//
// The set is open: a listing may name a kind this build has no constant for,
// and the answers travel as a map keyed by this type — one shape for every
// kind, so a new modality needs no new field on any type that carries it.
type Modality string

const (
	ModalityImage Modality = "image"
	ModalityPDF   Modality = "pdf"
	ModalityVideo Modality = "video"
	ModalityAudio Modality = "audio"
)

// Modalities is what a source said about the kinds of input a model takes: the
// key is the kind and the value is the answer. A kind absent from the map was
// never characterized — which is not the same as an answer of "no", and is what
// keeps a gate from refusing a model nobody assessed.
//
// The map is the whole answer: it says which kinds were characterized and what
// each answer was.
type Modalities map[Modality]bool

// Declared reports whether a source characterized the kind at all.
func (m Modalities) Declared(kind Modality) bool {
	_, ok := m[kind]
	return ok
}

// Supports reports the answer for kind: false when the kind was never
// characterized, which is the fail-open direction every gate reads.
func (m Modalities) Supports(kind Modality) bool { return m[kind] }

// Answer is the kind's answer as a row's own capability column wants it: nil
// while the kind was never characterized, so the catalog answers for it
// instead.
func (m Modalities) Answer(kind Modality) *bool {
	if !m.Declared(kind) {
		return nil
	}
	answer := m[kind]
	return &answer
}

// Copy returns the map's own copy, so a caller that shares it cannot change
// the answer another reader sees.
func (m Modalities) Copy() Modalities {
	if m == nil {
		return nil
	}
	out := make(Modalities, len(m))
	for kind, answer := range m {
		out[kind] = answer
	}
	return out
}

// ModalitiesOfList is the answer a listing's own modality list gives: it
// enumerates the kinds the model takes, so every kind this build tracks is
// characterized and the ones it does not name are a "no". An empty list
// characterizes nothing at all — the listing said nothing, which is not the
// same as saying "no" — so the map stays empty.
func ModalitiesOfList(names []string) Modalities {
	if len(names) == 0 {
		return nil
	}
	listed := make(map[string]bool, len(names))
	for _, name := range names {
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
			listed[name] = true
		}
	}
	out := make(Modalities, 4)
	for _, kind := range []Modality{ModalityImage, ModalityPDF, ModalityVideo, ModalityAudio} {
		out[kind] = listed[string(kind)]
	}
	return out
}

// modalityEntry is one kind as the wire carries it: the kind's name and the
// answer for it. The wire shape is a list of these, not a map, because a map's
// keys are field names to every casing pass between the server and the page —
// a modality named "input_audio" would come back renamed.
type modalityEntry struct {
	Kind      string `json:"kind"`
	Supported bool   `json:"supported"`
}

// MarshalJSON writes the set as the list of kinds it answers for, in a stable
// order. Every characterized kind is listed, including one whose answer is
// "no": the entry's presence is what says somebody characterized it.
func (m Modalities) MarshalJSON() ([]byte, error) {
	kinds := make([]Modality, 0, len(m))
	for kind := range m {
		kinds = append(kinds, kind)
	}
	sort.Slice(kinds, func(i, j int) bool { return kinds[i] < kinds[j] })
	entries := make([]modalityEntry, 0, len(kinds))
	for _, kind := range kinds {
		entries = append(entries, modalityEntry{Kind: string(kind), Supported: m[kind]})
	}
	return json.Marshal(entries)
}

// UnmarshalJSON reads the list back into the set.
func (m *Modalities) UnmarshalJSON(data []byte) error {
	var entries []modalityEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return err
	}
	if len(entries) == 0 {
		*m = nil
		return nil
	}
	out := make(Modalities, len(entries))
	for _, entry := range entries {
		kind := Modality(strings.ToLower(strings.TrimSpace(entry.Kind)))
		if kind == "" {
			continue
		}
		out[kind] = entry.Supported
	}
	*m = out
	return nil
}

// Modalities is the hit's answer about the kinds of input the model takes —
// the entry's own list, read the way the form and the picker read it.
func (h Hit) Modalities() Modalities {
	out := make(Modalities, 4)
	out[ModalityImage] = h.SupportsImage
	out[ModalityPDF] = h.SupportsPDF
	out[ModalityVideo] = h.SupportsVideo
	out[ModalityAudio] = h.SupportsAudio
	return out
}
