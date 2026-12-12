import { captureSubtitleWindowScene as capture } from '../../../installer/subtitle_window_capture.mjs';

export const subtitleWindowScenes = Object.freeze([
  { id: '01-subtitle-off', requirements: ['17.1', '17.2'], instruction: 'Open the existing User Configuration > Subtitle page in Off mode; show dependent fields disabled.' },
  { id: '02-subtitle-remove', requirements: ['17.2'], instruction: 'Select Remove; show detection/repair fields and disabled text conversion/rewrite controls.' },
  { id: '03-subtitle-remaster', requirements: ['17.3'], instruction: 'Select Remaster; show conversion, rewrite, long left-aligned font, style, output, and verification fields.' },
  { id: '04-form-json-explicit-values', requirements: ['17.1', '17.5'], instruction: 'Show explicit false/none/zero in the form and identical paths in the JSON subtitle tree.' },
  { id: '05-json-invalid-extension', requirements: ['17.5'], instruction: 'Show invalid Remaster output rejected without saving, then valid multi-block subtitle combinations and a top-level unknown extension preserved.' },
  { id: '06-autosave-readback', requirements: ['17.4'], instruction: 'Edit a subtitle field; capture autosave completion and server-readback values, including explicit false.' },
  { id: '07-autosave-conflict', requirements: ['17.4'], instruction: 'Reproduce a 409 conflict; capture remote takeover and verify no rejected local edit is replayed.' },
  { id: '08-history-old-diff', requirements: ['17.6', '17.9'], instruction: 'Open legacy history read-only and a legacy/new diff containing the complete subtitle domain without migration.' },
  { id: '09-history-copy-rollback', requirements: ['17.6'], instruction: 'Copy and roll back a subtitle history payload; show explicit false/none and extensions retained.' },
  { id: '10-history-lock', requirements: ['17.6', '17.9'], instruction: 'Lock new and legacy subtitle history; show complete payload behavior and correct lock/unlock routing.' },
  { id: '11-highlight-sidecar-copy', requirements: ['17.7'], instruction: 'Open Highlight media settings; show the same-name sidecar wording and unchanged subtitle_enabled field.' },
]);

export async function captureSubtitleWindowScene(computer, window, sceneId, outputDirectory, vmServiceUri = '') {
  const scene = subtitleWindowScenes.find((candidate) => candidate.id === sceneId);
  if (!scene) throw new Error(`Unknown admin acceptance scene: ${sceneId}`);
  return capture({ computer, window, scene, outputDirectory, vmServiceUri });
}
