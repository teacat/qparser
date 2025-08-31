package qparser

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrInvalidValue represents incorrect field value type
	ErrInvalidValue = errors.New("invalid value type")
	// ErrUnknownField represents encountering unknown field
	ErrUnknownField = errors.New("unknown field")
	// ErrCantSetField represents field cannot be set
	ErrCantSetField = errors.New("cannot set field")
	// ErrInvalidTarget represents target is not a pointer to struct
	ErrInvalidTarget = errors.New("target must be a pointer to a struct, or cannot be nil")
)

// IsQuery checks if the input string contains query syntax
func IsQuery(input string) bool {
	// Check if it contains field:value format
	return strings.Contains(input, ":")
}

// Unmarshal parses query string to target struct
func Unmarshal(input string, target any) error {
	return unmarshal(input, target, false)
}

// UnmarshalStrict strictly parses query string to target struct
// Returns ErrInvalidValue or ErrUnknownField, but continues parsing without interruption
func UnmarshalStrict(input string, target any) error {
	return unmarshal(input, target, true)
}

func unmarshal(input string, target any, strict bool) error {
	if target == nil {
		return ErrInvalidTarget
	}

	rv := reflect.ValueOf(target)
	if rv.Kind() != reflect.Ptr || rv.Elem().Kind() != reflect.Struct {
		return ErrInvalidTarget
	}

	elem := rv.Elem()
	typ := elem.Type()

	// Parse struct tags
	fieldMap := make(map[string]fieldInfo)
	var defaultField *fieldInfo

	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		tag := field.Tag.Get("query")
		if tag == "" {
			continue
		}

		parts := strings.Split(tag, ",")
		name := parts[0]
		info := fieldInfo{
			fieldIndex: i,
			fieldValue: elem.Field(i),
			fieldType:  field.Type,
			isDefault:  false,
			format:     "",
		}

		for j := 1; j < len(parts); j++ {
			part := strings.TrimSpace(parts[j])
			if part == "default" {
				info.isDefault = true
				defaultField = &info
			} else if after, ok := strings.CutPrefix(part, "format="); ok {
				info.format = after
			}
		}

		fieldMap[name] = info
	}

	// Parse all queries and preserve order
	remainingInput := input
	var errors []error

	// First process all known fields
	for fieldName, fieldInfo := range fieldMap {
		if fieldInfo.isDefault {
			continue // Skip default field, process later
		}

		// Find and remove this field from remainingInput
		pattern := fieldName + ":"
		if strings.Contains(remainingInput, pattern) {
			// Find field value
			if value, newInput := extractFieldValue(remainingInput, fieldName); value != "" {
				// Set field value
				if err := setField(fieldInfo.fieldValue, fieldInfo.fieldType, value, fieldInfo.format); err != nil && strict {
					errors = append(errors, fmt.Errorf("%w: field %s", ErrInvalidValue, fieldName))
				}
				// Update remaining input
				remainingInput = newInput
			}
		}
	}

	// Check if remaining query format contains unknown fields
	if strict && hasUnknownFields(remainingInput) {
		// Find first unknown field
		if unknownField := getFirstUnknownField(remainingInput); unknownField != "" {
			errors = append(errors, fmt.Errorf("%w: field %s", ErrUnknownField, unknownField))
		}
	}

	// Handle default field (all remaining content)
	if defaultField != nil {
		remainingInput = strings.TrimSpace(remainingInput)
		if remainingInput != "" {
			if err := setField(defaultField.fieldValue, defaultField.fieldType, remainingInput, defaultField.format); err != nil && strict {
				errors = append(errors, fmt.Errorf("%w: default field", ErrInvalidValue))
			}
		}
	}

	// Return first error (if any)
	if len(errors) > 0 {
		return errors[0]
	}

	return nil
}

type fieldInfo struct {
	fieldIndex int
	fieldValue reflect.Value
	fieldType  reflect.Type
	isDefault  bool
	format     string
}

// extractFieldValue extracts the value of specified field from input and returns remaining input
func extractFieldValue(input, fieldName string) (string, string) {
	pattern := fieldName + ":"
	index := strings.Index(input, pattern)
	if index == -1 {
		return "", input
	}

	// Find field start position
	start := index + len(pattern)
	if start >= len(input) {
		// Remove entire field part
		before := strings.TrimSpace(input[:index])
		return "", before
	}

	// Parse value (might have quotes)
	remaining := input[start:]
	var value strings.Builder
	var end int

	if len(remaining) > 0 && remaining[0] == '"' {
		// Handle quoted values
		i := 1
		for i < len(remaining) && remaining[i] != '"' {
			value.WriteByte(remaining[i])
			i++
		}
		if i < len(remaining) && remaining[i] == '"' {
			i++ // Skip closing quote
		}
		end = start + i
	} else {
		// Handle normal values (until next space or end)
		i := 0
		for i < len(remaining) && remaining[i] != ' ' {
			value.WriteByte(remaining[i])
			i++
		}
		end = start + i
	}

	// Remove field part and maintain order of other parts, handle spaces correctly
	before := input[:index]
	after := ""
	if end < len(input) {
		after = input[end:]
	}

	// Clean spaces and merge
	beforeTrimmed := strings.TrimSpace(before)
	afterTrimmed := strings.TrimSpace(after)

	var result string
	if beforeTrimmed == "" {
		result = afterTrimmed
	} else if afterTrimmed == "" {
		result = beforeTrimmed
	} else {
		result = beforeTrimmed + " " + afterTrimmed
	}

	return value.String(), result
}

// hasUnknownFields checks if input still contains unknown field formats
func hasUnknownFields(input string) bool {
	return strings.Contains(input, ":")
}

// getFirstUnknownField gets the name of the first unknown field
func getFirstUnknownField(input string) string {
	colonIndex := strings.Index(input, ":")
	if colonIndex == -1 {
		return ""
	}

	// Find the start of field name backwards
	start := colonIndex - 1
	for start >= 0 && input[start] != ' ' {
		start--
	}
	start++ // Adjust to actual start position

	return input[start:colonIndex]
}

// setField sets field value
func setField(field reflect.Value, fieldType reflect.Type, value string, format string) error {
	if !field.CanSet() {
		return ErrCantSetField
	}

	// Handle pointer types
	if fieldType.Kind() == reflect.Ptr {
		if field.IsNil() {
			field.Set(reflect.New(fieldType.Elem()))
		}
		return setField(field.Elem(), fieldType.Elem(), value, format)
	}

	// Handle slice types
	if fieldType.Kind() == reflect.Slice {
		return setSliceField(field, fieldType, value)
	}

	switch fieldType.Kind() {
	case reflect.String:
		field.SetString(value)
	case reflect.Bool:
		b, err := parseBool(value)
		if err != nil {
			field.SetBool(false) // Set to zero value
			return err
		}
		field.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		i, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			field.SetInt(0) // Set to zero value
			return err
		}
		field.SetInt(i)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		u, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			field.SetUint(0) // Set to zero value
			return err
		}
		field.SetUint(u)
	case reflect.Float32, reflect.Float64:
		f, err := strconv.ParseFloat(value, 64)
		if err != nil {
			field.SetFloat(0) // Set to zero value
			return err
		}
		field.SetFloat(f)
	default:
		if fieldType == reflect.TypeOf(time.Time{}) {
			return setTimeField(field, value, format)
		}
		return fmt.Errorf("unsupported field type: %s", fieldType.Kind())
	}

	return nil
}

// setSliceField sets slice field
func setSliceField(field reflect.Value, fieldType reflect.Type, value string) error {
	elemType := fieldType.Elem()
	values := strings.Split(value, ",")

	slice := reflect.MakeSlice(fieldType, len(values), len(values))

	for i, v := range values {
		v = strings.TrimSpace(v)
		elem := slice.Index(i)
		if err := setField(elem, elemType, v, ""); err != nil {
			// Continue processing other elements, but return error
			continue
		}
	}

	field.Set(slice)
	return nil
}

// setTimeField sets time field
func setTimeField(field reflect.Value, value, format string) error {
	var formats []string

	if format != "" {
		// Use custom format (supports multiple formats separated by spaces)
		formats = strings.Fields(format)
	} else {
		// Use default formats
		formats = []string{"2006", "2006-01", "2006-01-02"}
	}

	for _, fmt := range formats {
		if t, err := time.Parse(fmt, value); err == nil {
			field.Set(reflect.ValueOf(t))
			return nil
		}
	}

	// If all formats fail, set to zero value
	field.Set(reflect.ValueOf(time.Time{}))
	return fmt.Errorf("cannot parse time: %s", value)
}

// parseBool parses boolean value
func parseBool(s string) (bool, error) {
	switch strings.ToLower(s) {
	case "true", "t", "1", "yes", "y", "on":
		return true, nil
	case "false", "f", "0", "no", "n", "off":
		return false, nil
	default:
		return false, ErrInvalidValue
	}
}
