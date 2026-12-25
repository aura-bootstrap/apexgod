package dialect

import (
	"context"
	"errors"
	"time"

	"apexgod/engine/modelclient"
)

func init() {
	registerRoute("qwen3tts", routeSpec{
		scene:          "dialect.tts-native",
		extraScenes:    []string{"dialect.rewrite"},
		needsRef:       false,
		speakerAllowed: true,
		rewrite:        rewriteDialectCues,
	})
}

func rewriteDialectCues(ctx context.Context, rt *modelclient.RuntimeClient, session *modelclient.RuntimeSessionHandle, binding modelclient.ExecutionBindingRef, comp modelclient.ExecutionComponentRef, dialectName string, variant string, segs []modelclient.RuntimeDialectSegment) ([]modelclient.RuntimeDialectSegment, error) {
	out := make([]modelclient.RuntimeDialectSegment, len(segs))
	copy(out, segs)
	const chunkSize = 40
	for start := 0; start < len(out); start += chunkSize {
		end := start + chunkSize
		if end > len(out) {
			end = len(out)
		}
		cues := make([]modelclient.RuntimeDialectRewriteCue, 0, end-start)
		for _, s := range out[start:end] {
			cues = append(cues, modelclient.RuntimeDialectRewriteCue{ID: s.ID, Text: s.Text})
		}
		mapped := map[string]string{}
		err := runCenterJob(ctx, rt, session, binding, modelclient.RuntimeBody{
			Component: comp,
			DialectRewrite: &modelclient.RuntimeDialectRewriteInput{
				Dialect:       dialectName,
				Cues:          cues,
				PromptVariant: variant,
			},
		}, 15*time.Minute, func(_ *modelclient.RuntimeJob, res modelclient.RuntimeResult) error {
			if res.DialectRewrite == nil || len(res.DialectRewrite.Items) != len(cues) {
				return errors.New("dialect.rewrite returned invalid item count")
			}
			for _, item := range res.DialectRewrite.Items {
				mapped[item.ID] = item.Text
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		for i := start; i < end; i++ {
			text := mapped[out[i].ID]
			if text == "" {
				return nil, errors.New("dialect.rewrite missing segment id in result")
			}
			out[i].Text = text
		}
	}
	return out, nil
}
