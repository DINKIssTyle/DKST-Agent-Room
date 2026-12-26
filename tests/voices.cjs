const {chromium} = require("playwright");
const assert = require("node:assert/strict");
const buffer = require("node:fs").readFileSync(0);

(async () => {
  const browser = await chromium.launch({channel:"chrome", headless:true});
  try {
    const page = await browser.newPage({viewport:{width:780,height:580}});
    page.setDefaultTimeout(12000);
    page.on("pageerror", err => console.error(err));
    await page.goto(process.argv[2]);
    const button = name => page.getByRole("button",{name,exact:true});
    await button("음성 엔진").click();
    await button("음성 관리").click();
    await page.click("#clone");
    assert(await page.isDisabled("#save-voice"));
    await page.setInputFiles("#reference",{name:"샘플.wav",mimeType:"audio/wav",buffer});
    await page.click("#preview");
    await page.waitForSelector("#save-voice:enabled");
    if (process.env.DKST_PREVIEW) await page.screenshot({path:process.env.DKST_PREVIEW+"voice.png"});
    await page.click("#save-voice");
    await page.getByText("샘플",{exact:true}).waitFor();
    const row = name => page.locator(".voice-row").filter({hasText:name});
    await row("샘플").locator("[data-play]").click();
    await page.getByText("재생 완료").waitFor();
    await row("하늘").locator("[data-remove]").click();
    await page.getByText(/하늘 에이전트가 기본/).waitFor();
    await page.click("#cancel-delete");
    await row("하늘").locator("[data-remove]").click();
    await page.click("#delete-voice");
    await row("샘플").waitFor();
    assert.equal(await row("하늘").count(),0);
    await page.click("#close");
  } finally { await browser.close(); }
})();
