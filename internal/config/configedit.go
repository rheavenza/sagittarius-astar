package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// SetConfigValue sets the string at path (e.g. ["subagent", "api_key"]) in
// config.json, creating objects on the way, or removes it when value is
// nil. Other keys keep their order and values: the file is edited, not
// re-generated from FileConfig (which would bake in the built-in personas).
func SetConfigValue(path []string, value *string) error {
	cfg := Path()
	data, err := os.ReadFile(cfg)
	if errors.Is(err, os.ErrNotExist) {
		data = []byte("{}")
	} else if err != nil {
		return fmt.Errorf("config: cannot read %s: %w", cfg, err)
	}
	out, err := setJSONValue(data, path, value)
	if err != nil {
		return fmt.Errorf("config: %s: %w", cfg, err)
	}
	return writeFileAtomic(cfg, out)
}

func setJSONValue(data []byte, path []string, value *string) ([]byte, error) {
	obj, err := parseOrdered(data)
	if err != nil {
		return nil, err
	}
	if err := obj.set(path, value); err != nil {
		return nil, err
	}
	raw, err := obj.marshal()
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "", "  "); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

// orderedObject is a JSON object that remembers its key order.
type orderedObject struct {
	keys []string
	vals map[string]json.RawMessage
}

func parseOrdered(data []byte) (*orderedObject, error) {
	o := &orderedObject{vals: map[string]json.RawMessage{}}
	if len(bytes.TrimSpace(data)) == 0 || string(bytes.TrimSpace(data)) == "null" {
		return o, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errors.New("invalid JSON: not an object")
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("invalid JSON: %w", err)
		}
		key, _ := tok.(string)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, fmt.Errorf("invalid JSON: %w", err)
		}
		if _, dup := o.vals[key]; !dup {
			o.keys = append(o.keys, key)
		}
		o.vals[key] = raw
	}
	if _, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	return o, nil
}

func (o *orderedObject) set(path []string, value *string) error {
	if len(path) == 0 {
		return errors.New("empty path")
	}
	key := path[0]
	_, exists := o.vals[key]
	if len(path) == 1 {
		if value == nil {
			if exists {
				delete(o.vals, key)
				for i, k := range o.keys {
					if k == key {
						o.keys = append(o.keys[:i], o.keys[i+1:]...)
						break
					}
				}
			}
			return nil
		}
		raw, err := json.Marshal(*value)
		if err != nil {
			return err
		}
		o.put(key, raw)
		return nil
	}
	child := &orderedObject{vals: map[string]json.RawMessage{}}
	if exists {
		var err error
		if child, err = parseOrdered(o.vals[key]); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	} else if value == nil {
		return nil
	}
	if err := child.set(path[1:], value); err != nil {
		return err
	}
	raw, err := child.marshal()
	if err != nil {
		return err
	}
	o.put(key, raw)
	return nil
}

func (o *orderedObject) put(key string, raw json.RawMessage) {
	if _, ok := o.vals[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.vals[key] = raw
}

func (o *orderedObject) marshal() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(o.vals[k])
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// writeFileAtomic replaces path with data (mode 0600) through a temp file
// in the same directory (CreateTemp makes it 0600), so a crash never
// leaves half a config.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".config-*.json")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
