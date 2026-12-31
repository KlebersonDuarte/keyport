package main

import (
	"runtime"
	"time"
)

const (
	sampleInterval = 50 * time.Millisecond
	quietSamples   = 500 * time.Millisecond / sampleInterval
)

type parallelism struct {
	expanded bool
	quiet    int
}

func (p *parallelism) update(active int) {
	if !p.expanded {
		if active >= 32 {
			runtime.SetDefaultGOMAXPROCS()
			p.expanded = true
		}
		return
	}

	if active > 16 {
		p.quiet = 0
		return
	}
	p.quiet++
	if p.quiet == int(quietSamples) {
		runtime.GOMAXPROCS(1)
		p.expanded = false
		p.quiet = 0
	}
}
