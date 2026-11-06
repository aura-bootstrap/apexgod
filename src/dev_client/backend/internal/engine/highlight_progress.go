package engine

import "sync"

const HighlightStageTraditional = "traditional_generate"

type HighlightProgressEmitter struct {
	events          chan<- Event
	mu              sync.Mutex
	last            float64
	stageID         string
	sourceDone      map[int]struct{}
	traditionalDone map[int]struct{}
}

func NewHighlightProgressEmitter(events chan<- Event) *HighlightProgressEmitter {
	return &HighlightProgressEmitter{
		events: events, sourceDone: make(map[int]struct{}), traditionalDone: make(map[int]struct{}),
	}
}

func (p *HighlightProgressEmitter) Analysis(stage, message string, percent int) {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.emitStageLocked(stage, message, float64(percent)/100, float64(percent)/200)
}

func (p *HighlightProgressEmitter) Select() {
	p.Analysis("highlight_select", "高光目录已固定", 100)
}

func (p *HighlightProgressEmitter) StartSourceExport(total int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.emitStageLocked("highlight_source_export", "高光母版导出", sourceFraction(len(p.sourceDone), total), 0.5+0.1*sourceFraction(len(p.sourceDone), total))
}

func (p *HighlightProgressEmitter) SourceDone(seq, total int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, exists := p.sourceDone[seq]; exists {
		return
	}
	p.sourceDone[seq] = struct{}{}
	fraction := sourceFraction(len(p.sourceDone), total)
	p.emitStageLocked("highlight_source_export", "高光母版导出", fraction, 0.5+0.1*fraction)
}

func (p *HighlightProgressEmitter) Forward(ev Event, total int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch ev.Type {
	case EvStage:
		ev.StageID = HighlightStageTraditional
		if ev.Msg == "高光母版" {
			ev.StageID = "highlight_source_export"
		}
		p.stageID = ev.StageID
		p.emitLocked(ev, p.last)
	case EvStageProgress:
		ev.StageID = p.stageID
		if ev.StageID == "" {
			ev.StageID = HighlightStageTraditional
		}
		p.emitLocked(ev, p.last)
	case EvTaskDone:
		overall := p.last
		if ev.Msg != "中断" {
			if _, exists := p.traditionalDone[ev.TaskID]; !exists {
				p.traditionalDone[ev.TaskID] = struct{}{}
			}
			overall = 0.6 + 0.4*sourceFraction(len(p.traditionalDone), total)
		}
		p.emitLocked(ev, overall)
	case EvAllDone:
		p.emitLocked(ev, 1)
	default:
		emit(p.events, ev)
	}
}

func (p *HighlightProgressEmitter) emitStageLocked(stage, message string, local, overall float64) {
	if p.stageID != stage {
		p.stageID = stage
		p.emitLocked(Event{Type: EvStage, Msg: message, StageID: stage}, overall)
	}
	p.emitLocked(Event{Type: EvStageProgress, Pct: local, Msg: message, StageID: stage}, overall)
}

func (p *HighlightProgressEmitter) emitLocked(ev Event, overall float64) {
	if overall < p.last {
		overall = p.last
	}
	if overall > 1 {
		overall = 1
	}
	p.last = overall
	ev.OverallPct = &overall
	emit(p.events, ev)
}

func sourceFraction(done, total int) float64 {
	if total <= 0 {
		return 1
	}
	fraction := float64(done) / float64(total)
	if fraction < 0 {
		return 0
	}
	if fraction > 1 {
		return 1
	}
	return fraction
}
