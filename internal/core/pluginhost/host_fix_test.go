package pluginhost

import (
	"fmt"
	"sync"
	"testing"
)

func TestCappedBufferConcurrentSafe(t *testing.T) {
	cb := &cappedBuffer{limit: 1024}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				_, _ = cb.Write([]byte(fmt.Sprintf("writer-%d-line-%d\n", id, i)))
				_ = cb.String()
			}
		}(g)
	}
	wg.Wait()
	if len(cb.String()) == 0 || len(cb.String()) > 1024 {
		t.Fatalf("unexpected cappedBuffer length: %d", len(cb.String()))
	}
}
