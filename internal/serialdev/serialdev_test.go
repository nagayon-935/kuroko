package serialdev

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestList(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"tty.usbserial", "tty.usbmodem", "tty.Bluetooth-Incoming-Port", "cu.usbserial", "ttyUSB0", "ttyACM0", "unrelated"} {
		if err := os.Symlink("/dev/null", filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "tty.usbregular"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "tty.usbdirectory"), 0700); err != nil {
		t.Fatal(err)
	}
	got, err := List(root)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, name := range []string{"tty.usbmodem", "tty.usbserial", "ttyACM0", "ttyUSB0"} {
		want = append(want, filepath.Join(root, name))
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("devices = %q, want %q", got, want)
	}
}
