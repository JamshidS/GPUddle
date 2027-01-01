// Runs one Remotion step. Usage: node driver.mjs <probe|render|combine>
// The request is one JSON line on stdin. stdin then stays open for as long as
// the caller wants the work: EOF cancels it, so a dead parent never leaves
// Chrome or FFmpeg behind.
import {createRequire} from 'node:module';
import path from 'node:path';
import readline from 'node:readline';

const lines = readline.createInterface({input: process.stdin});
const req = JSON.parse(await new Promise((resolve) => lines.once('line', resolve)));
const require = createRequire(path.join(req.runtime, 'package.json'));
const {renderMedia, selectComposition, combineChunks, makeCancelSignal} = require('@remotion/renderer');

const {cancelSignal, cancel} = makeCancelSignal();
lines.once('close', () => {
	cancel();
	// Bounded wait for browser cleanup.
	setTimeout(() => process.exit(130), 5000);
});

const chromiumOptions = req.gl ? {gl: req.gl} : {};
const pick = () =>
	selectComposition({serveUrl: req.bundle, id: req.composition, inputProps: req.props ?? {}, chromiumOptions});

const steps = {
	async probe() {
		const c = await pick();
		return {fps: c.fps, width: c.width, height: c.height, frames: c.durationInFrames};
	},
	async render() {
		await renderMedia({
			serveUrl: req.bundle,
			composition: await pick(),
			inputProps: req.props ?? {},
			codec: 'h264-ts',
			audioCodec: 'aac',
			frameRange: [req.start, req.end],
			compositionStart: 0,
			enforceAudioTrack: true,
			forSeamlessAacConcatenation: true,
			numberOfGifLoops: null,
			outputLocation: req.video,
			separateAudioTo: req.audio,
			// Remotion rejects hardware encoding for h264-ts, the codec that
			// chunked renders need, so encoding stays on the CPU.
			hardwareAcceleration: 'disable',
			concurrency: req.concurrency || null,
			chromiumOptions,
			cancelSignal,
		});
		return {};
	},
	async combine() {
		await combineChunks({
			videoFiles: req.videos,
			audioFiles: req.audios,
			outputLocation: req.output,
			codec: 'h264',
			audioCodec: 'aac',
			fps: req.fps,
			framesPerChunk: req.framesPerChunk,
			compositionDurationInFrames: req.frames,
			preferLossless: false,
			cancelSignal,
		});
		return {};
	},
};

try {
	const result = await steps[process.argv[2]]();
	process.stdout.write(`\nGPUDDLE_RESULT ${JSON.stringify(result)}\n`, () => process.exit(0));
} catch (err) {
	process.stderr.write(`${err?.stack ?? err}\n`, () => process.exit(1));
}
