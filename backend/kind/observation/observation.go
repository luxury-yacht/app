// Package observation is the type boundary for retained projections. Each
// producer declares one payload type. Descriptors and stores can carry mixed
// observations, but only the typed reader can recover the payload.
package observation

import "encoding/gob"

// Value is sealed to prevent raw Kubernetes objects, rows and unrelated
// payloads from being assigned directly to retained storage. Nil means absent.
type Value interface{ observation() }

type record[T any] struct{ Data T }

func (record[T]) observation() {
	// Only records from this package may implement Value.
}

// Type pairs the writer and reader of a concrete observation. Declare the type
// alongside its payload, even for kinds that project facts only conditionally.
type Type[T any] struct{}

func Declare[T any]() Type[T] {
	gob.Register(record[T]{})
	return Type[T]{}
}

func (Type[T]) Store(data T) Value { return record[T]{Data: data} }

func (Type[T]) Read(value Value) (T, bool) {
	item, ok := value.(record[T])
	return item.Data, ok
}
