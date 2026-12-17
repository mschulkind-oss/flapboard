package config

import (
	"reflect"
	"testing"
)

func TestNormalizeConsumersLowercasesAndTrims(t *testing.T) {
	got, err := NormalizeConsumers([]ConsumerConfig{{
		Name:       "  Hayley ",
		Projects:   []string{" Demo ", ""},
		Boundaries: []string{"Work"},
	}})
	if err != nil {
		t.Fatalf("NormalizeConsumers: %v", err)
	}
	want := []ConsumerConfig{{Name: "hayley", Projects: []string{"demo"}, Boundaries: []string{"work"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("NormalizeConsumers = %+v, want %+v", got, want)
	}
}

func TestNormalizeConsumersRejectsInvalidAndDuplicateNames(t *testing.T) {
	for _, name := range []string{"", "human.x", "Bad Name", "-lead", "a/b"} {
		if _, err := NormalizeConsumers([]ConsumerConfig{{Name: name}}); err == nil {
			t.Errorf("NormalizeConsumers(%q) = nil error, want rejection", name)
		}
	}
	if _, err := NormalizeConsumers([]ConsumerConfig{{Name: "hayley"}, {Name: "HAYLEY"}}); err == nil {
		t.Error("duplicate consumer names must be rejected")
	}
}

func TestNormalizeConsumersEmptyIsNil(t *testing.T) {
	got, err := NormalizeConsumers(nil)
	if err != nil || got != nil {
		t.Fatalf("NormalizeConsumers(nil) = %v, %v; want nil, nil", got, err)
	}
}
