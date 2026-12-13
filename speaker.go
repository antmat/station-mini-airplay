package main

import "fmt"

// This Mini's SPK mute setter controls mute, but the getter reports speaker enable.
func speakerEnabled() (bool, error) {
	v, err := speakerControl(false, 0)
	if err != nil {
		return false, err
	}
	if v != 0 && v != 1 {
		return false, fmt.Errorf("unexpected SPK mute value %d", v)
	}
	return v == 1, nil
}

func setSpeaker(enabled bool) error {
	var mute int64
	if !enabled {
		mute = 1
	}
	if _, err := speakerControl(true, mute); err != nil {
		return err
	}
	state, err := speakerEnabled()
	if err != nil {
		return err
	}
	if state != enabled {
		return fmt.Errorf("SPK mute readback mismatch, speaker enabled=%v", state)
	}
	fmt.Printf("local speaker enabled=%v\n", enabled)
	return nil
}
