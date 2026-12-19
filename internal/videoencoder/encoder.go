// Package videoencoder provides optional low-delay hardware encoding for relays.
package videoencoder

// Encoder belongs to the relay writer. Encode returns a borrowed Annex B
// packet valid until the next call or Close. A nil packet requests tile recovery.
type Encoder interface {
	Encode(rgba []byte) []byte
	Close()
}
