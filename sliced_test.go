package tradesmart

import (
	"reflect"
	"testing"
)

// PlaceSlicedOrderParams has every PlaceOrderParams field with the same type, and a slice's PlaceOrderParams
// carries every one of them unchanged but the quantity.
func TestPlaceSlicedOrderParamsCarryEveryPlaceOrderField(t *testing.T) {
	order := reflect.TypeFor[PlaceOrderParams]()
	sliced := reflect.TypeFor[PlaceSlicedOrderParams]()
	var p PlaceSlicedOrderParams
	pv := reflect.ValueOf(&p).Elem()
	for i := range order.NumField() {
		f := order.Field(i)
		g, ok := sliced.FieldByName(f.Name)
		if !ok || g.Type != f.Type {
			t.Fatalf("PlaceSlicedOrderParams.%s missing or of another type", f.Name)
		}
		fillNonZero(t, pv.FieldByName(f.Name))
	}
	got := reflect.ValueOf(p.order(7))
	for i := range order.NumField() {
		name := order.Field(i).Name
		want := pv.FieldByName(name).Interface()
		if name == "Quantity" {
			want = int64(7)
		}
		if !reflect.DeepEqual(got.Field(i).Interface(), want) {
			t.Errorf("slice field %s = %v, want %v", name, got.Field(i).Interface(), want)
		}
	}
}

// fillNonZero sets v to a value that is not its zero value.
func fillNonZero(t *testing.T, v reflect.Value) {
	t.Helper()
	switch v.Kind() {
	case reflect.String:
		v.SetString("x-" + v.Type().Name())
	case reflect.Int64, reflect.Int:
		v.SetInt(42)
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Pointer:
		n := reflect.New(v.Type().Elem())
		fillNonZero(t, n.Elem())
		v.Set(n)
	case reflect.Struct:
		if v.Type() == reflect.TypeFor[Price]() {
			v.Set(reflect.ValueOf(PriceText("1.25")))
			return
		}
		t.Fatalf("no filler for %s", v.Type())
	default:
		t.Fatalf("no filler for %s", v.Type())
	}
}

// MaxSlices 0 (not given) is the contract's default of 25; a value given is kept.
func TestPlaceSlicedOrderMaxSlicesDefault(t *testing.T) {
	if got := (PlaceSlicedOrderParams{}).maxSlices(); got != 25 {
		t.Fatalf("default MaxSlices = %d, want 25", got)
	}
	if got := (PlaceSlicedOrderParams{MaxSlices: 26}).maxSlices(); got != 26 {
		t.Fatalf("MaxSlices 26 = %d", got)
	}
	if got := (PlaceSlicedOrderParams{MaxSlices: -1}).maxSlices(); got != -1 {
		t.Fatalf("MaxSlices -1 = %d, want -1 (refused by the plan)", got)
	}
}
