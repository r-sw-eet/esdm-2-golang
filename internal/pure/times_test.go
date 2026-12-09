package pure_test

import (
	"testing"

	"github.com/r-sw-eet/esdm-2-golang/internal/pure"
	"github.com/r-sw-eet/esdm-2-golang/internal/vectors"
)

// blueprint-test: V.delay
func TestVDelay(t *testing.T) {
	pure1(t, "delay", []string{"n"}, nil, func(i *pure.Object) any {
		return pure.Number(pure.Delay(int(vectors.Int(t, i, "n"))).Milliseconds())
	})
}

// blueprint-test: V.timer-due
func TestVTimerDue(t *testing.T) {
	pure1(t, "timer-due", []string{"from", "value", "unit"}, nil, func(i *pure.Object) any {
		from, ok := pure.At(i.At("from"))
		if !ok {
			t.Fatalf("no time: %s", pure.Text(i))
		}
		return pure.ISO(pure.After(from, vectors.Int(t, i, "value"), vectors.Text(t, i, "unit")))
	})
}

// blueprint-test: V.store-time
func TestVStoreTime(t *testing.T) {
	pure1(t, "store-time", []string{"time"}, nil, func(i *pure.Object) any {
		read, err := pure.StoreTime(vectors.Text(t, i, "time"))
		if err != nil {
			return err.Error()
		}
		return pure.ISO(read)
	})
}

// blueprint-test: V.window
func TestVWindow(t *testing.T) {
	pure1(t, "window", []string{"start", "steps"}, nil, func(i *pure.Object) any {
		var start *int64
		if i.At("start") != nil {
			n := vectors.Int(t, i, "start")
			start = &n
		}
		window := pure.NewWindow(start, nil)
		steps, _ := i.At("steps").([]any)
		saved := make([]any, 0, len(steps))
		for _, item := range steps {
			step := item.(*pure.Object)
			if step.Has("admit") {
				window.Admit(vectors.Int(t, step, "admit"), nil, 0)
			} else {
				window.Done(vectors.Int(t, step, "done"))
			}
			if at := window.Savable(); at != nil {
				saved = append(saved, pure.Number(*at))
			} else {
				saved = append(saved, nil)
			}
		}
		return saved
	})
}
