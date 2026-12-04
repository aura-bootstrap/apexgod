import { createHash } from 'node:crypto';
import { mkdir, writeFile } from 'node:fs/promises';
import path from 'node:path';

const pngSignature = Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]);

function decodePng(payload, label) {
  const bytes = Buffer.from(payload, 'base64');
  if (bytes.length < 1024 || !bytes.subarray(0, 8).equals(pngSignature)) {
    throw new Error(`Invalid ${label} PNG payload`);
  }
  return bytes;
}

async function captureFlutterVmFrame(vmServiceUri, sceneId) {
  const base = vmServiceUri.endsWith('/') ? vmServiceUri : `${vmServiceUri}/`;
  const vmResponse = await fetch(`${base}getVM`);
  if (!vmResponse.ok) throw new Error(`Flutter getVM failed for ${sceneId}: HTTP ${vmResponse.status}`);
  const vm = await vmResponse.json();
  const isolate = vm.result?.isolates?.find((candidate) => !candidate.isSystemIsolate);
  if (!isolate?.id) throw new Error(`No Flutter UI isolate returned for ${sceneId}`);
  const response = await fetch(`${base}_flutter.screenshot?isolateId=${encodeURIComponent(isolate.id)}`);
  if (!response.ok) throw new Error(`Flutter screenshot failed for ${sceneId}: HTTP ${response.status}`);
  const document = await response.json();
  const screenshot = document.result?.screenshot;
  if (typeof screenshot !== 'string' || screenshot.length === 0) {
    throw new Error(`Flutter screenshot returned no frame for ${sceneId}`);
  }
  const bytes = decodePng(screenshot, sceneId);
  return {
    bytes,
    width: bytes.readUInt32BE(16),
    height: bytes.readUInt32BE(20),
  };
}

export async function captureSubtitleWindowScene({
  computer,
  window,
  scene,
  outputDirectory,
  vmServiceUri = '',
}) {
  if (!computer || !window || !scene?.id || !outputDirectory) {
    throw new Error('computer, window, scene and outputDirectory are required');
  }
  const state = await computer.get_window_state({
    window,
    include_screenshot: true,
    include_text: true,
  });
  const screenshots = state.screenshots.filter((shot) =>
    (shot.window?.id ?? state.window.id) === window.id);
  if (screenshots.length !== 1) {
    throw new Error(`Expected one WGC frame for ${scene.id}; found ${screenshots.length}`);
  }
  const shot = screenshots[0];
  const match = /^data:image\/png;base64,([A-Za-z0-9+/=]+)$/.exec(shot.url);
  if (!match) throw new Error(`No PNG WGC frame returned for ${scene.id}`);
  const windowBytes = decodePng(match[1], `WGC ${scene.id}`);
  const vmFrame = vmServiceUri ? await captureFlutterVmFrame(vmServiceUri, scene.id) : null;
  const bytes = vmFrame?.bytes ?? windowBytes;

  await mkdir(outputDirectory, { recursive: true });
  const screenshotPath = path.join(outputDirectory, `${scene.id}.png`);
  const windowScreenshotPath = path.join(outputDirectory, `${scene.id}.window.png`);
  const accessibilityPath = path.join(outputDirectory, `${scene.id}.accessibility.txt`);
  const evidencePath = path.join(outputDirectory, `${scene.id}.json`);
  const sha256 = createHash('sha256').update(bytes).digest('hex');
  const windowSha256 = createHash('sha256').update(windowBytes).digest('hex');
  const accessibility = String(
    state.accessibility?.tree ?? state.accessibility?.document_text ?? '',
  );
  const evidence = {
    scene: scene.id,
    requirements: scene.requirements,
    expected: scene.instruction,
    screenshot: screenshotPath,
    windowScreenshot: vmFrame ? windowScreenshotPath : null,
    accessibility: accessibilityPath,
    screenshotId: shot.id,
    width: vmFrame?.width ?? shot.width ?? null,
    height: vmFrame?.height ?? shot.height ?? null,
    sha256,
    windowSha256,
    capture: vmFrame
      ? 'Flutter VM Service _flutter.screenshot; WGC retained for window identity and coordinates'
      : 'Windows.Graphics.Capture via Computer Use',
    status: 'CAPTURED_MANUAL_REVIEW_REQUIRED',
  };
  await writeFile(screenshotPath, bytes);
  if (vmFrame) await writeFile(windowScreenshotPath, windowBytes);
  await writeFile(accessibilityPath, accessibility, 'utf8');
  await writeFile(evidencePath, `${JSON.stringify(evidence, null, 2)}\n`, 'utf8');
  await writeFile(
    path.join(outputDirectory, 'manifest.jsonl'),
    `${JSON.stringify(evidence)}\n`,
    { encoding: 'utf8', flag: 'a' },
  );
  return {
    state,
    shot,
    evidence,
    frameUrl: `data:image/png;base64,${bytes.toString('base64')}`,
  };
}
