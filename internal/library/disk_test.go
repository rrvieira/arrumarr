package library

import (
	"reflect"
	"testing"
)

func TestMergeDisks(t *testing.T) {
	const nas = 17268860907520
	got := MergeDisks([]Disk{
		{Free: 5440609816576, Total: nas, Movies: true},
		{Free: 20e9, Total: 60e9, Movies: true},
		// The same disk, read a moment later, while a download writes.
		{Free: 5440609816576 - 3e9, Total: nas, TV: true},
		// Another of the same size, emptier.
		{Free: 9e12, Total: nas, TV: true},
	})
	want := []Disk{
		{Free: 5440609816576, Total: nas, Movies: true, TV: true},
		{Free: 20e9, Total: 60e9, Movies: true},
		{Free: 9e12, Total: nas, TV: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("merged = %+v, want %+v", got, want)
	}
	if names := []string{got[0].Name(), got[1].Name(), got[2].Name()}; !reflect.DeepEqual(names, []string{"Movies and TV", "Movies", "TV"}) {
		t.Errorf("names = %q", names)
	}
	if got := MergeDisks(nil); got == nil || len(got) != 0 {
		t.Errorf("no disks merged = %#v, want an empty list", got)
	}
}

func TestLow(t *testing.T) {
	d := Disk{Free: 900e9, Total: 2e12}
	if !d.Low(1e12) || d.Low(900e9) || d.Low(0) {
		t.Errorf("%+v low below 1 TB, 900 GB, never = %v, %v, %v; want true, false, false", d, d.Low(1e12), d.Low(900e9), d.Low(0))
	}
}
