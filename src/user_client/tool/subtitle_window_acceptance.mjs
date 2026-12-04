import { captureSubtitleWindowScene as capture } from '../../../installer/subtitle_window_capture.mjs';

export const subtitleWindowScenes = Object.freeze([
  { id: '01-wizard-off', requirements: ['15.2'], instruction: 'Open the subtitle wizard step with Off selected; capture the unchanged defaults.' },
  { id: '02-wizard-remove-disabled', requirements: ['15.2', '15.3'], instruction: 'Select Remove only; show conversion, rewrite, and font controls disabled.' },
  { id: '03-wizard-remaster-long-font', requirements: ['15.3', '15.4'], instruction: 'Select Remaster, traditional conversion, rewrite, font override, and a long left-aligned font name.' },
  { id: '04-wizard-font-missing', requirements: ['15.4'], instruction: 'With a nonempty font list missing the current font, show the missing-font reason and disabled Next button.' },
  { id: '05-wizard-summary', requirements: ['15.5'], instruction: 'Open final confirmation; show mode, conversion, rewrite, and the complete font selection.' },
  { id: '06-run-version-stages', requirements: ['15.6'], instruction: 'Run at least two versions in different subtitle stages; show independent stage labels and progress.' },
  { id: '07-run-partial-artifacts', requirements: ['15.6', '15.7'], instruction: 'Show partial completion with outputs plus enabled MP4/SRT/ASS/report entries and disabled missing files.' },
  { id: '08-run-zero-output-error', requirements: ['15.6', '15.9'], instruction: 'Show zero-output partial as failure, sanitized diagnostics, and the resume action.' },
  { id: '09-run-remove-artifacts', requirements: ['15.7'], instruction: 'For Remove only, show MP4 and risk report entries with no empty SRT/ASS entries.' },
]);

export async function captureSubtitleWindowScene(computer, window, sceneId, outputDirectory, vmServiceUri = '') {
  const scene = subtitleWindowScenes.find((candidate) => candidate.id === sceneId);
  if (!scene) throw new Error(`Unknown user acceptance scene: ${sceneId}`);
  return capture({ computer, window, scene, outputDirectory, vmServiceUri });
}
