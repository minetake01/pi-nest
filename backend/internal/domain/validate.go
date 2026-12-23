package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
)

const maxSafeInteger = 1<<53 - 1

// Object is a decoded JSON object. Numbers stay json.Number, so what the Hub
// stores is what the sender wrote.
type Object = map[string]any

type missing struct{}

// Field tells an absent key from an explicit null: the wire format gives them
// different meanings.
func Field(object Object, key string) any {
	if value, ok := object[key]; ok {
		return value
	}
	return missing{}
}

func IsMissing(value any) bool {
	_, ok := value.(missing)
	return ok
}

func Decode(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, fmt.Errorf("unexpected data after the JSON value")
	}
	return value, nil
}

// Marshal leaves <, > and & as they are: event search matches the stored text.
func Marshal(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

// Check reads fields out of decoded JSON and keeps the first failure, so a
// parser can read a whole object and look at Err once.
type Check struct{ Err error }

func (c *Check) Fail(path, detail string) {
	if c.Err == nil {
		c.Err = Invalid(path, detail)
	}
}

func (c *Check) Object(value any, path string) Object {
	object, ok := value.(Object)
	if !ok {
		c.Fail(path, "expected an object")
	}
	return object
}

func (c *Check) Array(value any, path string) []any {
	array, ok := value.([]any)
	if !ok {
		c.Fail(path, "expected an array")
	}
	return array
}

func (c *Check) String(value any, path string) string {
	text := strings.TrimSpace(c.Verbatim(value, path))
	if text == "" {
		c.Fail(path, "must not be empty")
	}
	return text
}

// Verbatim keeps the text exactly as sent, empty included.
func (c *Check) Verbatim(value any, path string) string {
	text, ok := value.(string)
	if !ok {
		c.Fail(path, "expected a string")
	}
	return text
}

// Prose is stored verbatim, because trimming would corrupt a quote; only an
// all-whitespace value is invalid.
func (c *Check) Prose(value any, path string) string {
	text := c.Verbatim(value, path)
	if text == "" {
		c.Fail(path, "must not be empty")
	}
	if strings.TrimSpace(text) == "" {
		c.Fail(path, "must not be blank")
	}
	return text
}

func (c *Check) Nullable(value any, path string) *string {
	if value == nil {
		return nil
	}
	text := c.String(value, path)
	return &text
}

func (c *Check) Optional(value any, path string) *string {
	if IsMissing(value) {
		return nil
	}
	text := c.String(value, path)
	return &text
}

func (c *Check) Enum(value any, path string, allowed []string) string {
	text, ok := value.(string)
	if !ok || !slices.Contains(allowed, text) {
		quoted := make([]string, len(allowed))
		for index, item := range allowed {
			quoted[index] = quote(item)
		}
		c.Fail(path, "expected one of "+strings.Join(quoted, ", "))
	}
	return text
}

func (c *Check) Bool(value any, path string) bool {
	result, ok := value.(bool)
	if !ok {
		c.Fail(path, "expected a boolean")
	}
	return result
}

func (c *Check) Number(value any, path string) float64 {
	number, ok := value.(json.Number)
	if !ok {
		c.Fail(path, "expected a finite number")
		return 0
	}
	result, err := number.Float64()
	if err != nil {
		c.Fail(path, "expected a finite number")
	}
	return result
}

func (c *Check) Integer(value any, path string, minimum, maximum int64) int64 {
	number, ok := value.(json.Number)
	if !ok {
		c.Fail(path, "expected a safe integer")
		return 0
	}
	result, err := number.Float64()
	if err != nil || result != math.Trunc(result) || math.Abs(result) > maxSafeInteger {
		c.Fail(path, "expected a safe integer")
		return 0
	}
	if int64(result) < minimum {
		c.Fail(path, fmt.Sprintf("must be >= %d", minimum))
	}
	if int64(result) > maximum {
		c.Fail(path, fmt.Sprintf("must be <= %d", maximum))
	}
	return int64(result)
}

func (c *Check) Count(value any, path string) int64 {
	return c.Integer(value, path, 0, maxSafeInteger)
}

func (c *Check) Strings(value any, path string) []string {
	items := c.Array(value, path)
	result := make([]string, 0, len(items))
	for index, item := range items {
		result = append(result, c.String(item, fmt.Sprintf("%s[%d]", path, index)))
	}
	return result
}

var rfc3339 = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$`)

func ParseTime(value string) (time.Time, bool) {
	if !rfc3339.MatchString(value) {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	return parsed, err == nil
}

func (c *Check) Time(value any, path string) string {
	text, _ := value.(string)
	if _, ok := ParseTime(text); !ok {
		c.Fail(path, "must be an RFC3339 timestamp")
	}
	return text
}
