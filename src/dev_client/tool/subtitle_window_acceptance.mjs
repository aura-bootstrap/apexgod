import { captureSubtitleWindowScene as capture } from '../../../installer/subtitle_window_capture.mjs';

export const subtitleWindowScenes = Object.freeze([
  { id: '01-config-remove-detection', requirements: ['16.2'], instruction: 'Open Subtitle configuration in Remove mode; show the five shared fields and disabled conversion, rewrite, and font controls, with no advanced detection/output groups.' },
  { id: '02-config-text-style', requirements: ['16.3', '16.4'], instruction: 'In Remaster mode show conversion, rewrite, and a long left-aligned font in the same three groups as User; advanced detection/output groups must remain absent.' },
  { id: '03-config-form-json', requirements: ['16.5'], instruction: 'Show explicit false/none/zero in the declarative form and the same subtitle tree in JSON.' },
  { id: '04-config-invalid-json', requirements: ['16.2', '16.5'], instruction: 'Show an invalid Remaster output combination rejected without replacing the last valid JSON tree.' },
  { id: '05-config-history', requirements: ['16.6', '16.7'], instruction: 'Show autosave, full-subtitle history diff/copy/rollback/lock, and legacy history remaining read-only.' },
  { id: '06-wizard-font-missing', requirements: ['16.1'], instruction: 'Write the five subtitle leaves to global configuration first, including a missing default font; create from the real wizard without task-level subtitle controls or a subtitle request key.' },
  { id: '07-wizard-summary', requirements: ['16.1'], instruction: 'Write all five subtitle leaves to global configuration first; show the final task summary without subtitle rows and create a request with no subtitle key.' },
  { id: '08-run-version-stages', requirements: ['16.1', '16.8'], instruction: 'Run at least two versions in different subtitle stages; show independent stages, progress, and sanitized failures.' },
  { id: '09-run-partial-artifacts', requirements: ['16.1'], instruction: 'Show partial completion with enabled MP4/SRT/report entries and ASS disabled because the file is missing.' },
  { id: '10-run-zero-output', requirements: ['16.1', '16.8'], instruction: 'Show zero-output partial as failure with sanitized diagnostics and resume; do not label it partial success.' },
  { id: '11-ai-generation-isolation', requirements: ['16.9'], instruction: 'Open AI face generation and its navigation; show that no traditional subtitle page or fields entered this workspace.' },
]);

export async function captureSubtitleWindowScene(computer, window, sceneId, outputDirectory, vmServiceUri = '') {
  const scene = subtitleWindowScenes.find((candidate) => candidate.id === sceneId);
  if (!scene) throw new Error(`Unknown dev acceptance scene: ${sceneId}`);
  return capture({ computer, window, scene, outputDirectory, vmServiceUri });
}
