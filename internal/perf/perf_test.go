// Package perf times search and vocab on many copies of a real textbook.
package perf

import (
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"

	"notekeeper/internal/extract"
	"notekeeper/internal/search"
	"notekeeper/internal/store"
	"notekeeper/internal/vocab"
)

// NK_PERF=1 go test ./internal/perf -run TestBookScale -v  (uses the big PDF in the project folder)
func TestBookScale(t *testing.T) {
	if os.Getenv("NK_PERF") == "" {
		t.Skip("set NK_PERF=1 to time search and vocab on many copies of a textbook")
	}
	data, err := os.ReadFile("../../100_Go_Mistakes_and_How_to_Avoid_Them.pdf")
	if err != nil {
		t.Skip("book not present")
	}
	t0 := time.Now()
	pages, err := extract.Pages("pdf", data)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, p := range pages {
		total += len(p)
	}
	t.Logf("book: %d pages, %d KB of text, extracted in %s", len(pages), total>>10, time.Since(t0))
	for _, n := range []int{10, 40} {
		var slides []store.Slide
		for i := 0; i < n; i++ {
			slides = append(slides, store.Slide{ID: fmt.Sprint(i), Title: "Book", Course: fmt.Sprintf("CS %d", i%20), Pages: pages})
		}
		var ms runtime.MemStats
		runtime.GC()
		t1 := time.Now()
		r := search.Run("goroutine", search.Options{}, nil, slides)
		ts := time.Since(t1)
		t1 = time.Now()
		search.Run("zzzqqq", search.Options{}, nil, slides)
		tn := time.Since(t1)
		t1 = time.Now()
		terms := vocab.Compute(nil, slides, vocab.Options{})
		tv := time.Since(t1)
		t1 = time.Now()
		vocab.Compute(nil, slides, vocab.Options{InScope: func(c string) bool { return c == "CS 1" }})
		tv1 := time.Since(t1)
		runtime.ReadMemStats(&ms)
		t.Logf("%3d books: search hit %s (%d results), search miss %s, vocab all %s (%d terms), vocab one class %s, heap %d MB",
			n, ts, len(r.Results), tn, tv, len(terms), tv1, ms.HeapInuse>>20)
	}
}

func BenchmarkVocab(b *testing.B) {
	data, err := os.ReadFile("../../100_Go_Mistakes_and_How_to_Avoid_Them.pdf")
	if err != nil {
		b.Skip()
	}
	pages, _ := extract.Pages("pdf", data)
	var slides []store.Slide
	for i := 0; i < 5; i++ {
		slides = append(slides, store.Slide{ID: fmt.Sprint(i), Title: "Book", Course: fmt.Sprintf("CS %d", i), Pages: pages})
	}
	c := vocab.NewCache()
	b.Run("all", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			vocab.Compute(nil, slides, vocab.Options{Cache: c})
		}
	})
	b.Run("one class", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			vocab.Compute(nil, slides, vocab.Options{Cache: c, InScope: func(s string) bool { return s == "CS 1" }})
		}
	})
	b.Run("no cache", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			vocab.Compute(nil, slides, vocab.Options{})
		}
	})
}

func BenchmarkSearch(b *testing.B) {
	data, err := os.ReadFile("../../100_Go_Mistakes_and_How_to_Avoid_Them.pdf")
	if err != nil {
		b.Skip()
	}
	pages, _ := extract.Pages("pdf", data)
	var slides []store.Slide
	for i := 0; i < 5; i++ {
		slides = append(slides, store.Slide{ID: fmt.Sprint(i), Title: "Book", Course: fmt.Sprintf("CS %d", i), Pages: pages})
	}
	c := search.NewCache()
	search.Run("x", search.Options{Cache: c}, nil, slides)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		search.Run("goroutine leak", search.Options{Cache: c}, nil, slides)
	}
}

// NK_PERF=1 go test ./internal/perf -run TestVocabMemory -v
func TestVocabMemory(t *testing.T) {
	if os.Getenv("NK_PERF") == "" {
		t.Skip("set NK_PERF=1")
	}
	data, err := os.ReadFile("../../100_Go_Mistakes_and_How_to_Avoid_Them.pdf")
	if err != nil {
		t.Skip()
	}
	pages, _ := extract.Pages("pdf", data)
	var slides []store.Slide
	for i := 0; i < 75; i++ {
		slides = append(slides, store.Slide{ID: fmt.Sprint(i), Title: "Book", Course: fmt.Sprintf("CS %d", i), Pages: pages})
	}
	var ms runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&ms)
	base := ms.HeapInuse
	c := vocab.NewCache()
	var peak uint64
	stop := make(chan bool)
	go func() {
		var m runtime.MemStats
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
			}
			runtime.ReadMemStats(&m)
			peak = max(peak, m.HeapInuse)
		}
	}()
	t0 := time.Now()
	vocab.Compute(nil, slides, vocab.Options{Cache: c, Reuse: true})
	all := time.Since(t0)
	t0 = time.Now()
	vocab.Compute(nil, slides, vocab.Options{Cache: c, Reuse: true, InScope: func(s string) bool { return s == "CS 3" }})
	one := time.Since(t0)
	close(stop)
	runtime.GC()
	runtime.ReadMemStats(&ms)
	t.Logf("75 books: vocab all %s, one class %s; heap peak +%d MB, kept afterwards +%d MB",
		all, one, (peak-base)>>20, (ms.HeapInuse-base)>>20)
}
