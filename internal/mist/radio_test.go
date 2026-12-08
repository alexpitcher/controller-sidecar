package mist

import "testing"

func TestRadioBodyAccepts240On5(t *testing.T) {
	if !ValidRadioBody([]byte(`{"radio_config":{"band_5":{"bandwidth":240}}}`)) {
		t.Fatal("240 MHz refused")
	}
	if ValidRadioBody([]byte(`{"radio_config":{"band_5":{"bandwidth":241}}}`)) {
		t.Fatal("241 accepted")
	}
}
