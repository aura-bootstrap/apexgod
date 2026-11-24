package engine

import "sync"

const HighlightStageTraditional = "traditional_generate"

type HighlightProgressEmitter struct {
	events          chan<- Event
	mu              sync.Mutex
	last            float64
	stageID         string
	total           int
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
	p.emitStageLocked(stage, message, float64(percent)/100, p.outputFraction())
}

func (p *HighlightProgressEmitter) Select() {
	p.Analysis("highlight_select", "高光目录已固定", 100)
}

func (p *HighlightProgressEmitter) StartSourceExport(total int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.setTotalLocked(total)
	p.emitStageLocked("highlight_source_export", "高光母版导出", sourceFraction(len(p.sourceDone), total), p.outputFraction())
}

func (p *HighlightProgressEmitter) SourceDone(seq, total int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, exists := p.sourceDone[seq]; exists {
		return
	}
	p.sourceDone[seq] = struct{}{}
	p.setTotalLocked(total)
	fraction := sourceFraction(len(p.sourceDone), total)
	p.emitStageLocked("highlight_source_export", "高光母版导出", fraction, p.outputFraction())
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
		p.setTotalLocked(total)
		p.emitLocked(ev, p.outputFraction())
	case EvStageProgress:
		ev.StageID = p.stageID
		if ev.StageID == "" {
			ev.StageID = HighlightStageTraditional
		}
		p.setTotalLocked(total)
		p.emitLocked(ev, p.outputFraction())
	case EvTaskDone:
		p.setTotalLocked(total)
		if ev.Msg == "成功" {
			if _, exists := p.traditionalDone[ev.TaskID]; !exists {
				p.traditionalDone[ev.TaskID] = struct{}{}
			}
		}
		p.emitLocked(ev, p.outputFraction())
	case EvAllDone, EvPartialDone:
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

func (p *HighlightProgressEmitter) setTotalLocked(total int) {
	if total > 0 {
		p.total = total
	}
}

// 总进度只按已产出切片数/目标数折算,分析/选片/母版导出不占权重段,未出片恒 0。
func (p *HighlightProgressEmitter) outputFraction() float64 {
	if p.total <= 0 {
		return 0
	}
	return sourceFraction(len(p.traditionalDone), p.total)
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
