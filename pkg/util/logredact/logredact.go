// Copyright © 2026 OpenIM. All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package logredact removes credentials and message content from values before they are logged.
package logredact

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/openimsdk/tools/log"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// Mask replaces every redacted value.
const Mask = "***"

// contentKeys are the lower-case names of fields that hold what users wrote to each other.
var contentKeys = map[string]struct{}{
	"content":    {},
	"newcontent": {},
	"oldcontent": {},
	"packets":    {}, // parts of a stream message
	"title":      {}, // offline push title and text, usually a preview of the message
	"desc":       {},
	"drafttext":  {},
}

// secretKeyParts mark a field as a credential if its lower-case name contains one of them.
var secretKeyParts = []string{"token", "secret", "password", "passwd", "pwd"}

// secretKeys are the lower-case names of credentials that secretKeyParts does not cover.
var secretKeys = map[string]struct{}{
	"uri":  {}, // database connection string, may include the password
	"sign": {},
}

type value struct {
	v any
}

// Value wraps v so that it is logged with credentials and message content masked. Protobuf messages keep their usual
// text format, strings and byte slices are treated as JSON text, and other values are logged as JSON without their
// empty fields. The work is done when the log entry is written, so it costs nothing if the level is off.
func Value(v any) fmt.Stringer {
	return value{v: v}
}

// Format implements log.LogFormatter, so that values which shorten themselves in simplified logs still do so.
func (r value) Format() any {
	if f, ok := r.v.(log.LogFormatter); ok && f != nil {
		short := f.Format()
		if s, ok := short.(string); ok {
			return s // a summary such as "len is 60"
		}
		return value{v: short}
	}
	return r
}

func (r value) String() string {
	var (
		data      []byte
		omitEmpty bool
	)
	switch v := r.v.(type) {
	case proto.Message:
		// Work on a copy, the message is still in use.
		m := proto.Clone(v)
		redactProto(m.ProtoReflect())
		return fmt.Sprint(m)
	case string:
		data = []byte(v)
	case []byte:
		data = v
	default:
		var err error
		if data, err = json.Marshal(v); err != nil {
			return fmt.Sprintf("[%T can not be logged]", v)
		}
		omitEmpty = true
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return ""
	}
	res, ok := redactJSON(data, omitEmpty)
	if !ok {
		// The text may contain anything, so only its size is safe to log.
		return fmt.Sprintf("[%d bytes, not JSON]", len(data))
	}
	return res
}

// URI masks the credentials in the query of a request URI.
func URI(uri string) string {
	path, rawQuery, ok := strings.Cut(uri, "?")
	if !ok {
		return uri
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return path + "?" + Mask
	}
	masked := false
	for key := range query {
		if isSecretKey(key) {
			query[key] = []string{Mask}
			masked = true
		}
	}
	if !masked {
		return uri
	}
	return path + "?" + query.Encode()
}

// WithoutQuery removes the query of a URL, for example the signature of a presigned object URL.
func WithoutQuery(rawURL string) string {
	base, _, ok := strings.Cut(rawURL, "?")
	if !ok {
		return rawURL
	}
	return base + "?" + Mask
}

func redactJSON(data []byte, omitEmpty bool) (string, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil || dec.More() {
		return "", false
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(redact(v, omitEmpty)); err != nil {
		return "", false
	}
	return strings.TrimSuffix(buf.String(), "\n"), true
}

func redactProto(m protoreflect.Message) {
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		if isContentKey(fd.JSONName()) || isSecretKey(fd.JSONName()) {
			maskField(m, fd)
			return true
		}
		isMessage := fd.Message() != nil
		switch {
		case fd.IsMap():
			if fd.MapValue().Message() != nil {
				v.Map().Range(func(_ protoreflect.MapKey, elem protoreflect.Value) bool {
					redactProto(elem.Message())
					return true
				})
			}
		case fd.IsList():
			if isMessage {
				for i := range v.List().Len() {
					redactProto(v.List().Get(i).Message())
				}
			}
		case isMessage:
			redactProto(v.Message())
		case fd.Kind() == protoreflect.StringKind:
			if res, ok := redactNested(v.String()); ok {
				m.Set(fd, protoreflect.ValueOfString(res))
			}
		}
		return true
	})
}

// maskField hides the value of a sensitive field. Numbers and booleans are kept, as in JSON.
func maskField(m protoreflect.Message, fd protoreflect.FieldDescriptor) {
	var mask protoreflect.Value
	switch fd.Kind() {
	case protoreflect.StringKind:
		mask = protoreflect.ValueOfString(Mask)
	case protoreflect.BytesKind:
		mask = protoreflect.ValueOfBytes([]byte(Mask))
	}
	switch {
	case fd.IsList() && mask.IsValid():
		list := m.NewField(fd).List()
		list.Append(mask)
		m.Set(fd, protoreflect.ValueOfList(list))
	case fd.IsList(), fd.IsMap(), fd.Message() != nil:
		m.Clear(fd)
	case mask.IsValid():
		m.Set(fd, mask)
	}
}

// redactNested handles fields that hold JSON text, such as a whole config file in the config API.
func redactNested(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") && !strings.HasPrefix(s, "[") {
		return "", false
	}
	return redactJSON([]byte(s), false)
}

func redact(v any, omitEmpty bool) any {
	switch v := v.(type) {
	case map[string]any:
		for key, elem := range v {
			switch {
			case omitEmpty && isEmpty(elem):
				delete(v, key)
			case needMask(key, elem):
				v[key] = Mask
			default:
				v[key] = redact(elem, omitEmpty)
			}
		}
	case []any:
		for i := range v {
			v[i] = redact(v[i], omitEmpty)
		}
	case string:
		if res, ok := redactNested(v); ok {
			return res
		}
	}
	return v
}

func isEmpty(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case bool:
		return !v
	case json.Number:
		return v == "0"
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}

func needMask(key string, v any) bool {
	switch v := v.(type) {
	case nil, bool, json.Number:
		return false
	case string:
		if v == "" {
			return false
		}
	}
	return isContentKey(key) || isSecretKey(key)
}

func isContentKey(key string) bool {
	_, ok := contentKeys[strings.ToLower(key)]
	return ok
}

func isSecretKey(key string) bool {
	key = strings.ToLower(key)
	if _, ok := secretKeys[key]; ok {
		return true
	}
	for _, part := range secretKeyParts {
		if strings.Contains(key, part) {
			return true
		}
	}
	return false
}
