const assert = require("node:assert/strict");
const { chromium } = require("playwright");

(async () => {
  const browser = await chromium.launch({ channel: "chrome", headless: true });
  try {
    const page = await browser.newPage();
    await page.setContent('<button id="mic"></button>');
    await page.evaluate(() => {
      window.$ = id => document.getElementById(id);
      window.icon = () => "";
    });
    await page.addScriptTag({ path: "web/speech.js" });
    for (const rate of [24000, 44100, 48000]) {
      for (const format of ["s16", "f32", "mulaw"]) {
        const result = await page.evaluate(async ({rate, format}) => {
          const context = new OfflineAudioContext(1, rate, rate);
          const samples = Float32Array.from({length: 24000},
            (_, i) => 0.5 * Math.sin(2 * Math.PI * 7000 * i / 24000));
          let encoded = samples;
          if (format === "s16") encoded = Int16Array.from(samples, x => Math.round(x * 32767));
          if (format === "mulaw") encoded = Int8Array.from(samples, x =>
            Math.round(Math.sign(x) * Math.log1p(255 * Math.abs(x)) * 127 / Math.log(256)));
          const pcm = btoa(new Uint8Array(encoded.buffer).reduce((s, x) => s + String.fromCharCode(x), ""));
          const source = context.createBufferSource();
          source.buffer = await speechBuffer(context, {rate: 24000, format, pcm});
          source.connect(context.destination);
          source.start();
          const output = (await context.startRendering()).getChannelData(0);
          // Ignore the filter transient at either end of the test tone.
          const middle = output.subarray(rate / 10, rate * 9 / 10);
          const amplitude = hz => 2 * Math.abs(middle.reduce((sum, x, i) =>
            sum + x * Math.sin(2 * Math.PI * hz * i / rate), 0)) / middle.length;
          return {frames: source.buffer.length, tone: amplitude(7000),
            image: rate === 24000 ? 0 : amplitude(17000)};
        }, {rate, format});
        console.log(rate, format, result);
        assert(Math.abs(result.frames - rate) <= 1);
        assert(Math.abs(result.tone - 0.5) < 0.02);
        assert(result.image < 0.001);
      }
    }
  } finally {
    await browser.close();
  }
})();
