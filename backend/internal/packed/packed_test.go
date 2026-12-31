package packed

import (
	"bytes"
	"strings"
	"sync"
	"testing"
)

func TestWhatIsPackedComesBack(t *testing.T) {
	var group sync.WaitGroup
	for _, data := range [][]byte{{}, []byte("short"), []byte(strings.Repeat("a longer text. ", 100_000))} {
		for range 4 {
			group.Go(func() {
				small, err := Pack(data)
				if err != nil {
					t.Error(err)
					return
				}
				if back, err := Unpack(small); err != nil || !bytes.Equal(back, data) {
					t.Errorf("%d bytes came back as %d: %v", len(data), len(back), err)
				}
			})
		}
	}
	group.Wait()
	if _, err := Unpack([]byte("damaged")); err == nil {
		t.Error("damaged data was unpacked")
	}
}
