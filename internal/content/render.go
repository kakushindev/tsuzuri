package content

import (
	"bytes"
	"encoding/json"
	"errors"

	"tsuzuri/internal/enrollment"
)

// appendValue writes the JSON value of one rendered column. Integers,
// booleans and JSON are already JSON text; non-finite floats have no JSON
// form and become null; everything else (bigint, decimal, UUID, text,
// dates and times) is a string.
func appendValue(buf *bytes.Buffer, typ string, text *string) error {
	if text == nil {
		buf.WriteString("null")
		return nil
	}
	switch typ {
	case "integer", "boolean", "json":
		buf.WriteString(*text)
	case "number":
		switch *text {
		case "NaN", "Infinity", "-Infinity":
			buf.WriteString("null")
		default:
			buf.WriteString(*text)
		}
	default:
		return appendString(buf, *text)
	}
	return nil
}

func appendString(buf *bytes.Buffer, s string) error {
	data, err := json.Marshal(s)
	buf.Write(data)
	return err
}

// appendObject writes an expanded target: the rendered values of fields.
func appendObject(buf *bytes.Buffer, fields []*enrollment.ModelField, values []*string) error {
	if len(values) != len(fields) {
		return errors.New("content: expanded row shape mismatch")
	}
	buf.WriteByte('{')
	for i, f := range fields {
		if i > 0 {
			buf.WriteByte(',')
		}
		if err := appendString(buf, f.Name); err != nil {
			return err
		}
		buf.WriteByte(':')
		if err := appendValue(buf, f.Type, values[i]); err != nil {
			return err
		}
	}
	buf.WriteByte('}')
	return nil
}

func appendRelation(buf *bytes.Buffer, o output, text *string) error {
	if text == nil {
		buf.WriteString("null")
		return nil
	}
	if !o.expand {
		return appendValue(buf, o.target.model.PrimaryKeyType, text)
	}
	var values []*string
	if err := json.Unmarshal([]byte(*text), &values); err != nil {
		return err
	}
	return appendObject(buf, o.expanded, values)
}

func appendJunction(buf *bytes.Buffer, o output, text *string) error {
	var items []json.RawMessage
	if text != nil {
		if err := json.Unmarshal([]byte(*text), &items); err != nil {
			return err
		}
	}
	more := len(items) > maxJunctionItems
	if more {
		items = items[:maxJunctionItems]
	}
	buf.WriteString(`{"items":[`)
	for i, item := range items {
		if i > 0 {
			buf.WriteByte(',')
		}
		if o.expand {
			var values []*string
			if err := json.Unmarshal(item, &values); err != nil {
				return err
			}
			if err := appendObject(buf, o.expanded, values); err != nil {
				return err
			}
			continue
		}
		var id string
		if err := json.Unmarshal(item, &id); err != nil {
			return err
		}
		if err := appendValue(buf, o.target.model.PrimaryKeyType, &id); err != nil {
			return err
		}
	}
	buf.WriteString(`],"hasMore":`)
	if more {
		buf.WriteString("true}")
	} else {
		buf.WriteString("false}")
	}
	return nil
}

// item renders one result row (one text per output, in plan order).
func (p *plan) item(values []*string) (json.RawMessage, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, o := range p.outputs {
		if i > 0 {
			buf.WriteByte(',')
		}
		if err := appendString(&buf, o.field.Name); err != nil {
			return nil, err
		}
		buf.WriteByte(':')
		var err error
		switch {
		case o.field.Junction:
			err = appendJunction(&buf, o, values[i])
		case o.field.Relation:
			err = appendRelation(&buf, o, values[i])
		default:
			err = appendValue(&buf, o.field.Type, values[i])
		}
		if err != nil {
			return nil, err
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}
