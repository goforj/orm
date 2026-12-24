package orm

import "reflect"

// hookReference preserves cycles and repeated references in serialized data.
// Two slices may share a starting address but expose different elements.
type hookReference struct {
	typ     reflect.Type
	address uintptr
	length  int
}

// cloneHookValue isolates mutable data without running codecs before validation.
// Private state stays opaque, just as it does for ordinary mapped scalars.
func cloneHookValue(v reflect.Value, seen map[hookReference]reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		return cloneHookValue(v.Elem(), seen)
	case reflect.Pointer, reflect.Map, reflect.Slice:
		if v.IsNil() {
			return v
		}
		key := hookReference{typ: v.Type(), address: v.Pointer()}
		if v.Kind() == reflect.Slice {
			key.length = v.Len()
		}
		if existing, ok := seen[key]; ok {
			return existing
		}
		switch v.Kind() {
		case reflect.Pointer:
			out := reflect.New(v.Type().Elem()).Convert(v.Type())
			seen[key] = out
			out.Elem().Set(cloneHookValue(v.Elem(), seen))
			return out
		case reflect.Map:
			out := reflect.MakeMapWithSize(v.Type(), v.Len())
			seen[key] = out
			for it := v.MapRange(); it.Next(); {
				out.SetMapIndex(it.Key(), cloneHookValue(it.Value(), seen))
			}
			return out
		default:
			out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
			seen[key] = out
			if v.Type().Elem().Kind() == reflect.Uint8 {
				reflect.Copy(out, v)
				return out
			}
			for i := range v.Len() {
				out.Index(i).Set(cloneHookValue(v.Index(i), seen))
			}
			return out
		}
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := range v.NumField() {
			if out.Field(i).CanSet() {
				out.Field(i).Set(cloneHookValue(v.Field(i), seen))
			}
		}
		return out
	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		for i := range v.Len() {
			out.Index(i).Set(cloneHookValue(v.Index(i), seen))
		}
		return out
	default:
		return v
	}
}
