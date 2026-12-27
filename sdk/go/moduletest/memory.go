package moduletest

import "encoding/json/jsontext"

// The bounds of what the engine remembers for a connection's programs.
const (
	maxKeys   = 256
	maxKey    = 200
	maxValue  = 64 << 10
	maxMemory = 1 << 20
)

// memory is what a connection's programs had the engine remember, for as long as
// nothing changes of what the company gave.
type memory struct {
	with string // what the company had given
	of   map[string]jsontext.Value
}

func (r *run) read(key string) result {
	if err := r.counts(); err != nil {
		return result{Refused: err.Error()}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	value, there := r.memory.of[key]
	if !there {
		value = jsontext.Value("null")
	}
	return result{Value: value}
}

func (r *run) write(key string, value jsontext.Value) result {
	err := r.counts()
	r.mu.Lock()
	defer r.mu.Unlock()
	all := len(value)
	for other, has := range r.memory.of {
		if other != key {
			all += len(has)
		}
	}
	_, there := r.memory.of[key]
	switch {
	case err != nil:
	case value == nil:
		err = refuse("a write needs a value, or null to clear its key")
	case key == "" || len(key) > maxKey:
		err = refuse("a key has 1 to %d characters", maxKey)
	case string(value) == "null":
		delete(r.memory.of, key)
	case len(value) > maxValue:
		err = refuse("a value has at most %d KiB", maxValue>>10)
	case !there && len(r.memory.of) == maxKeys:
		err = refuse("the connection has %d keys already, which is the most", maxKeys)
	case all > maxMemory:
		err = refuse("the connection's values come to more than %d MiB with this one", maxMemory>>20)
	default:
		if r.memory.of == nil {
			r.memory.of = map[string]jsontext.Value{}
		}
		r.memory.of[key] = value
	}
	if err != nil {
		r.t.Logf("the engine does not remember %.60q: %v", key, err)
		return result{Refused: err.Error()}
	}
	return result{}
}
