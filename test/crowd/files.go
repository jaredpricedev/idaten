package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"math/rand/v2"
	"time"
)

func logText(size int) []byte {
	var b bytes.Buffer
	t := time.Now().Add(-time.Hour)
	for b.Len() < size {
		t = t.Add(rand.N(3 * time.Second))
		fmt.Fprintf(&b, "%s level=%s app=%s node=worker-%d msg=\"request done\" status=%d took=%dms trace=%016x\n", t.UTC().Format(time.RFC3339Nano), pick([]string{"info", "info", "info", "warn"}), pick(apps), 1+rand.IntN(12), []int{200, 200, 204, 404, 500}[rand.IntN(5)], rand.IntN(900), rand.Uint64())
	}
	return b.Bytes()
}

// graph draws two lines over a grid, so that a picture in the channel looks like what people post there.
func graph() []byte {
	const w, h = 1280, 640
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{250, 251, 252, 255}
			if (y-40)%100 == 0 || (x-60)%150 == 0 {
				c = color.RGBA{222, 228, 232, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	line := func(c color.RGBA, level, wave float64) {
		v := level
		last := int(v)
		for x := 60; x < w-20; x++ {
			v += (level-v)*0.02 + (rand.Float64()-0.5)*wave
			y := int(math.Max(30, math.Min(h-30, v+30*math.Sin(float64(x)/90))))
			for k := min(y, last) - 1; k <= max(y, last)+1; k++ {
				img.SetRGBA(x, k, c)
				img.SetRGBA(x+1, k, c)
			}
			last = y
		}
	}
	line(color.RGBA{14, 98, 112, 255}, 180+rand.Float64()*120, 14)
	line(color.RGBA{190, 84, 58, 255}, 380+rand.Float64()*120, 9)
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}
