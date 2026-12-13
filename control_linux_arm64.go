package main

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// Linux UAPI snd_ctl_elem_value on aarch64. The mixer name, unlike
// its numeric index, survives changes to the kernel control list.
type controlValue struct {
	NumID, Interface, Device, Subdevice uint32
	Name                                [44]byte
	Index, Indirect                     uint32
	Values                              [128]int64
	Reserved                            [128]byte
}

func speakerControl(write bool, value int64) (int64, error) {
	flags := os.O_RDONLY
	op := uintptr(0x12)
	if write {
		flags = os.O_RDWR
		op = 0x13
	}
	card, err := os.OpenFile("/dev/snd/controlC0", flags, 0)
	if err != nil {
		return 0, err
	}
	defer card.Close()
	ctl := controlValue{Interface: 2}
	copy(ctl.Name[:], "SPK mute")
	ctl.Values[0] = value
	request := uintptr(3<<30) | unsafe.Sizeof(ctl)<<16 | 'U'<<8 | op
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, card.Fd(), request, uintptr(unsafe.Pointer(&ctl)))
	if errno != 0 {
		return 0, fmt.Errorf("SPK mute ioctl %x: %w", op, errno)
	}
	return ctl.Values[0], nil
}
