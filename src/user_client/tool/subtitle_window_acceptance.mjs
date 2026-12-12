import { captureSubtitleWindowScene as capture } from '../../../installer/subtitle_window_capture.mjs';

export const subtitleWindowScenes = Object.freeze([
  { id: '01-config-off', requirements: ['15.2'], instruction: 'In global subtitle configuration, save Off with explicit none/false defaults, then create a task whose request contains no subtitle key.' },
  { id: '02-config-remove-disabled', requirements: ['15.2', '15.3'], instruction: 'Save Remove only in global configuration; show conversion, rewrite, and font controls disabled, then create a subtitle-free task.' },
  { id: '03-config-remaster-long-font', requirements: ['15.3', '15.4'], instruction: 'Save global Remaster, traditional conversion, rewrite, font override, and a complete bundled font selection; then create a subtitle-free task.' },
  { id: '04-config-font-dependency', requirements: ['15.4'], instruction: 'With global Remaster enabled and font override off, show the bundled-font dropdown disabled; save first, then create a subtitle-free task.' },
  { id: '05-config-create-wire', requirements: ['15.5'], instruction: 'Show the saved five global subtitle leaves and the confirmation that the subsequent isolated create request omits subtitle entirely.' },
  { id: '06-run-version-stages', requirements: ['15.6'], instruction: 'Run at least two versions in different subtitle stages; show independent stage labels and progress.' },
  { id: '07-run-partial-artifacts', requirements: ['15.6', '15.7'], instruction: 'Show partial completion with enabled MP4/SRT/report entries and ASS disabled because the file is missing.' },
  { id: '08-run-zero-output-error', requirements: ['15.6', '15.9'], instruction: 'Show zero-output partial as failure, sanitized diagnostics, and the resume action.' },
  { id: '09-run-remove-artifacts', requirements: ['15.7'], instruction: 'For Remove only, show MP4 and risk report entries with no empty SRT/ASS entries.' },
  { id: '10-wizard-summary', requirements: ['15.5'], instruction: 'Save the five subtitle leaves globally, then show the real four-step wizard final summary without subtitle controls or subtitle rows.' },
  { id: '11-wizard-create', requirements: ['15.5'], instruction: 'Create from the real four-step wizard after saving global subtitle configuration; the create request must omit subtitle entirely.' },
]);

export async function captureSubtitleWindowScene(computer, window, sceneId, outputDirectory, vmServiceUri = '') {
  const scene = subtitleWindowScenes.find((candidate) => candidate.id === sceneId);
  if (!scene) throw new Error(`Unknown user acceptance scene: ${sceneId}`);
  return capture({ computer, window, scene, outputDirectory, vmServiceUri });
}
