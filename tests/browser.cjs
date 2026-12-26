const { chromium } = require("playwright");
(async () => {
  const b = await chromium.launch({
    channel: "chrome",
    headless: true,
    args: ["--no-first-run"],
  });
  try {
    const [admin, web] = process.argv.slice(2);
    const a = await b.newPage({ viewport: { width: 780, height: 580 } }),
      context = await b.newContext({ viewport: { width: 390, height: 844 } }),
      p = await context.newPage();
    for (const v of [a, p]) {
      v.setDefaultTimeout(3800);
      v.on("pageerror", (e) => console.log("error", e.message));
      v.on("console", (m) => {
        if (m.type() == "error") console.log(m.text());
      });
    }
    const assertAnimated = async (locator) => {
      const first = await locator.screenshot();
      for (let i = 0; i < 10; i++) {
        await new Promise(resolve => setTimeout(resolve, 110));
        if (!first.equals(await locator.screenshot())) return;
      }
      throw Error("아바타가 정지된 상태입니다. " + locator);
    };
    await a.goto(admin);
    let keys = [];
    for (let name of ["디키", "닷", "뮤즈"]) {
      await a.getByText("참여자 추가", { exact: true }).first().click();
      await a.click(keys.length ? "[data-app=other]" : "[data-app=human]");
      await a.fill("[name=name]", name);
      if (name !== "뮤즈") {
        await a.setInputFiles("#avatar-file", web.endsWith("/agent-room")
          ? name === "디키" ? "tests/avatar.gif" : "tests/avatar.webp"
          : "web/icon-192.png");
        await a.waitForSelector("#avatar-preview .has-photo");
        if (web.endsWith("/agent-room")) await assertAnimated(a.locator("#avatar-preview .has-photo"));
      }
      if (keys.length) await a.selectOption("[name=kind]", "rest");
      if (name==="닷") await a.selectOption("[name=voice]", {label:"테스트 음성.01"});
      await a.click("#entry button.primary");
      keys.push(await a.inputValue("#key"));
      await a.click("#close");
    }
    const assert = require("node:assert/strict");
    const checkModal = async (page, footer = "", mustScroll = false) => {
      const layout = await page.locator("#dialog .modal-body").evaluate((body, footer) => {
        const dialog = body.closest("dialog");
        const close = dialog.querySelector("#close");
        const action = footer && dialog.querySelector(footer);
        body.scrollTop = 0;
        const top = close.getBoundingClientRect().top;
        const bottom = action && action.getBoundingClientRect().bottom;
        body.scrollTop = body.scrollHeight;
        const result = {
          title: dialog.querySelector("h2").textContent,
          fixed: top >= 0 && close.getBoundingClientRect().top === top &&
            (!footer || (action && bottom <= innerHeight && action.getBoundingClientRect().bottom === bottom)),
          contained: dialog.scrollHeight === dialog.clientHeight && body.scrollWidth === body.clientWidth,
          scrolls: body.scrollTop > 0,
        };
        body.scrollTop = 0;
        return result;
      }, footer);
      assert(layout.fixed && layout.contained && (!mustScroll || layout.scrolls), JSON.stringify(layout));
    };
    assert.equal(await a.locator(".people-list .has-photo").count(),2);
    const dot = a.locator(".item").filter({ hasText: "닷" });
    assert.match(await dot.locator(".grow small").innerText(), /REST API · 테스트 음성\.01/);
    const action = async (label, row = dot) => {
      if (["재발급", "키 취소", "삭제"].includes(label))
        await row.getByRole("button", { name: "더보기" }).click();
      await row.getByRole("button", { name: label, exact: true }).click();
    };
    for (const width of [640, 706, 780]) {
      await a.setViewportSize({ width, height: 580 });
      const boxes = await a.locator(".people-list .item").evaluateAll((rows) =>
        rows.map((row) => {
          const main = row.querySelector(".item-main").getBoundingClientRect(),
            bar = row.querySelector(".actions").getBoundingClientRect();
          return [
            row.clientHeight,
            main.right <= bar.left && row.scrollWidth <= row.clientWidth,
          ];
        }),
      );
      assert(
        boxes.length === 3 &&
          boxes.every(([height, fits]) => fits && height === boxes[0][0]),
      );
      if (process.env.DKST_PREVIEW)
        await a.screenshot({ path: process.env.DKST_PREVIEW + width + ".png" });
    }
    await action("더보기");
    await a.keyboard.press("Escape");
    assert(await dot.locator(".action-menu").isHidden());
    const status = async (key) =>
      (
        await fetch(web + "/api/v1/me", {
          headers: { Authorization: "Bearer " + key },
        })
      ).status;
    await action("API 키 복사");
    await a.getByText("닷 API 키를 복사했습니다.").waitFor();
    await action("재발급");
    await a.click("#close");
    assert.equal(await status(keys[1]), 200);
    await action("재발급");
    await a.click("#entry button.primary");
    const replacement = await a.inputValue("#key");
    assert.equal(await status(keys[1]), 401);
    assert.equal(await status(replacement), 200);
    await a.click("#close");
    await action("키 취소");
    await a.click("#entry button.primary");
    await a.waitForSelector("#dialog", { state: "hidden" });
    assert.equal(await status(replacement), 401);
    assert.equal(await dot.getByText("API 키 복사").count(), 0);
    await action("키 발급");
    keys[1] = await a.inputValue("#key");
    await a.click("#copy");
    await a.locator("#dialog #toast").waitFor();
    await a.click("#close");
    await a.getByText("연동 안내", { exact: true }).first().click();
    await a.fill("#origin", "https://0.0.0.0:8787");
    assert(await a.isDisabled("#copyGuide"));
    await a.fill("#origin", "https://chat.example.com:8787");
    await checkModal(a, "#copyGuide", true);
    await a.evaluate(() => {
      Object.defineProperty(navigator, "clipboard", {
        value: { writeText: async (text) => (window.copied = text) },
      });
    });
    await a.click("#copyGuide");
    const guide = await a.evaluate(() => window.copied);
    assert(
      guide.includes("https://chat.example.com:8787/api/v1") &&
        guide.includes("@닷") &&
        guide.includes("GET /events") &&
        !keys.some((k) => guide.includes(k)),
    );
    await a.click("#close");
    await a.getByText("음성 엔진", {exact:true}).click();
    await a.getByRole("button",{name:"음성 관리"}).click();
    await a.getByText("테스트 음성.01",{exact:true}).waitFor();
    await a.getByRole("button",{name:"음성 폴더 열기"}).waitFor();
    await a.click("#close");
    await a.getByText("서버 설정", { exact: true }).click();
    await a.getByRole("button",{name:"데이터 폴더 열기"}).waitFor();
    await a.getByText(/room\.db$/).waitFor();
    await a.route("**/manage/choose-file", (route) =>
      route.fulfill({
        json: {
          path:
            route.request().postDataJSON().field === "cert"
              ? "/tmp/인증서 체인.pem"
              : "",
        },
      }),
    );
    await a.fill('[name="keyfile"]', "/tmp/old.pem");
    await a.click('[data-field="cert"]');
    await a.click('[data-field="keyfile"]');
    await a.waitForSelector('[data-field="keyfile"]:enabled');
    assert.equal(await a.inputValue("[name=cert]"), "/tmp/인증서 체인.pem");
    assert.equal(await a.inputValue("[name=keyfile]"), "/tmp/old.pem");
    await a.fill("[name=addr]", "0.0.0.0:0");
    await a.check("[name=proxy]");
    assert.equal(await a.inputValue("[name=addr]"), "127.0.0.1:0");
    assert(await a.isHidden("[name=cert]"));
    assert(await a.isHidden("[name=proxy_ip]"));
    await a.fill("[name=addr]", "192.168.0.5:8787");
    assert(await a.isVisible("[name=proxy_ip]"));
    assert(await a.locator("[name=proxy_ip]").evaluate(el => el.required));
    await a.click("#useLocalProxy");
    assert.equal(await a.inputValue("[name=addr]"), "127.0.0.1:8787");
    assert(await a.isHidden("[name=proxy_ip]"));
    assert(await a.locator("[name=proxy_ip]").evaluate(el => el.disabled && !el.required && !new FormData(el.form).has("proxy_ip")));
    await a.fill("[name=public_url]", "https://chat.example.com/agent-room/");
    await a.click("#iisWizard summary");
    await a.click("#iisPreview");
    await a.waitForSelector("#iisXML");
    assert((await a.inputValue("#iisXML")).includes("http://127.0.0.1:8787/{R:1}"));
    await a.fill("[name=addr]", "192.168.0.5:8787");
    assert(await a.isHidden("#iisResult"));
    await a.fill("[name=proxy_ip]", "192.168.0.4");
    await a.fill("[name=addr]", "0.0.0.0:0");
    await a.fill("[name=public_url]", "https://chat.example.com/agent-room/");
    await a.click("#net button.primary");
    await a.locator(".status-addr").getByText("https://chat.example.com/agent-room", {exact:true}).waitFor();
    assert.equal(await a.inputValue("[name=proxy_ip]"), "192.168.0.4");
    await a.locator("#side").getByText("참여자", { exact: true }).click();
    await action("연동 안내");
    assert.equal(await a.inputValue("#origin"), "https://chat.example.com/agent-room");
    await a.click("#copyGuide");
    assert((await a.evaluate(() => window.copied)).includes("/agent-room/api/v1"));
    await a.selectOption("[name=guideMode]", "browser");
    await a.click("#copyGuide");
    const browserGuide = await a.evaluate(() => window.copied);
    assert(browserGuide.includes("https://chat.example.com/agent-room/") && browserGuide.includes("대기 요청") && !keys.some(k=>browserGuide.includes(k)));
    await a.click("#close");
    await p.goto(web + "/");
    await p.waitForFunction(async () => (await navigator.serviceWorker.getRegistration())?.active);
    assert.equal(await p.evaluate(async () => (await navigator.serviceWorker.ready).scope), web + "/");
    assert.equal(await p.evaluate(() => document.querySelector('link[rel="manifest"]').href), web + "/site.webmanifest");
    const selection = (page, selector) =>
      page
        .locator(selector)
        .first()
        .evaluate((el) => getComputedStyle(el).userSelect);
    assert.equal(await selection(a, ".page-head h1"), "none");
    assert.equal(await selection(a, ".status-addr"), "text");
    assert.equal(await selection(p, "#signin h1"), "none");
    assert.equal(await selection(p, "#token"), "text");
    const manifest = await (await fetch(web + "/site.webmanifest")).json();
    assert.equal(manifest.name, "DKST Agent Room");
    assert.equal(manifest.short_name, manifest.name);
    for (const entry of manifest.icons) {
      const size = await p.evaluate(async (src) => {
        const img = new Image();
        img.src = src;
        await img.decode();
        return img.naturalWidth + "x" + img.naturalHeight;
      }, entry.src);
      assert.equal(size, entry.sizes);
    }
    await p.evaluate(() => navigator.serviceWorker.ready.then(() => true));
    if (process.env.DKST_PREVIEW)
      await p.screenshot({ path: process.env.DKST_PREVIEW + "login.png" });
    const worker = p.context().serviceWorkers()[0];
    const simulatePush = data => worker.evaluate(async data => {
      const original = self.registration.showNotification;
      let result;
      self.registration.showNotification = async (title, options) => {result = {title,options};};
      const event = new PushEvent("push", {data:JSON.stringify(data)});
      event.waitUntil = () => {};
      self.dispatchEvent(event);
      self.registration.showNotification = original;
      return result;
    }, data);
    const shown = await simulatePush({title:"라운지",agent:"닷",room:1,message:5});
    const boardPush = await simulatePush({title:"라운지 게시판",board:2,room:1,post:1});
    assert.equal(boardPush.options.data.post, 1);
    assert.equal(boardPush.options.data.board, 2);
    assert(boardPush.options.body.includes("새 게시물"));
    assert.equal(shown.title,"라운지");
    assert.equal(shown.options.data.room,1);
    assert(shown.options.body.includes("닷"));
    assert(!(await p.isChecked("#remember")));
    await p.fill("#token", keys[0]);
    await p.click("#signin button");
    await p.waitForSelector("#push-settings",{state:"attached"});
    if (web.endsWith("/agent-room")) {
      // HTTPS page backed by the local fixture. No request leaves the test environment.
      const panel = await b.newPage();
      const origin = "https://chat.example.com";
      await panel.route("**/*", async route => {
        const url = new URL(route.request().url());
        if (url.origin !== origin) return route.abort();
        const res = await route.fetch({url: web + url.pathname + url.search});
        await route.fulfill({response:res});
      });
      await panel.addInitScript(() => {
        let sub;
        Object.defineProperty(Notification,"permission",{get:()=>"granted"});
        Notification.requestPermission=async()=>"granted";
        Object.defineProperty(navigator.serviceWorker,"ready",{value:Promise.resolve({
          pushManager:{
            getSubscription:async()=>sub,
            subscribe:async options=>sub={options,toJSON:()=>({
              endpoint:"https://fcm.googleapis.com/test",
              keys:{auth:"YWJjZGVmZ2hpamtsbW5vcA",p256dh:btoa(String.fromCharCode(...options.applicationServerKey)).replaceAll("+","-").replaceAll("/","_").replaceAll("=","")}
            })}
          }
        })});
        navigator.serviceWorker.register=async()=>{};
      });
      await panel.goto(origin+"/");
      await panel.fill("#token",keys[0]);
      await panel.click("#signin button");
      await panel.click("#push-settings");
      await panel.check("[name=enable]");
      await panel.check("[name=foreground]");
      await panel.fill("[name=label]","테스트 태블릿");
      await panel.click("#entry button.primary");
      await panel.waitForSelector("#dialog",{state:"hidden",timeout:4000});
      await panel.click("#push-settings");
      assert(await panel.isChecked("[name=foreground]"));
      assert.equal(await panel.inputValue("[name=label]"),"테스트 태블릿");
      await panel.uncheck("[name=enable]");
      await panel.check("[name=posts]");
      await panel.selectOption("[name=boardMode]", "selected");
      await panel.locator("[name=boardId]").first().check();
      await panel.selectOption("[name=schedule]", "range");
      await panel.fill("[name=start]", "08:30");
      await panel.click("#entry button.primary");
      await panel.waitForSelector("#dialog",{state:"hidden"});
      await panel.click("#push-settings");
      assert(!(await panel.isChecked("[name=enable]")));
      assert(await panel.isChecked("[name=posts]"));
      assert(await panel.locator("[name=boardId]").first().isChecked());
      assert.equal(await panel.inputValue("[name=start]"), "08:30");
      assert.equal(await panel.inputValue("[name=end]"), "22:00");
      await panel.click("#close");
      await a.getByText("푸시 기기",{exact:true}).click();
      await a.locator(".push-row").filter({hasText:"테스트 태블릿"}).waitFor();
      await a.locator(".push-row button").click();
      await a.click("#close");
      await a.locator(".push-row button").click();
      await a.click("#entry button.primary");
      await a.getByText("등록된 기기가 없습니다").waitFor();
      await a.locator("#side").getByText("참여자",{exact:true}).click();
      await panel.click("#push-settings");
      assert(!(await panel.isChecked("[name=enable]")));
      await panel.check("[name=enable]");
      await panel.click("#entry button.primary");
      await panel.waitForSelector("#dialog",{state:"hidden",timeout:4000});
      await panel.click("#push-settings");
      await panel.uncheck("[name=enable]");
      await panel.click("#entry button.primary");
      await panel.waitForSelector("#dialog",{state:"hidden",timeout:4000});
      await panel.close();
    }
    // Regular empty reads should animate an idle agent, independent of jobs.
    if (web.endsWith("/agent-room")) {
      for (let i = 0; i < 5; i++) {
        if (i) await p.waitForTimeout(500);
        const response = await fetch(web + "/api/v1/events", {
          headers: { Authorization: "Bearer " + keys[2] },
        });
        assert.deepEqual(await response.json(), []);
      }
      await p.evaluate(() => poll());
      const idle = p.locator("#suggest .poll-cycle");
      assert.equal(await idle.innerText(), "@뮤즈");
      assert.equal(await p.locator("#suggest .has-turn").count(), 0);
      assert(await idle.evaluate(chip => {
        const animation = chip.turnAnimation;
        const {duration, delay} = animation.effect.getTiming();
        const fillAt = phase => {
          animation.currentTime = duration * phase + delay;
          return parseFloat(getComputedStyle(chip).backgroundSize);
        };
        return fillAt(.95) < 10 && fillAt(1.05) > 90;
      }));
      await idle.waitFor({ state: "detached", timeout: 5000 });
    }
    await p.click("#suggest button:nth-child(2)");
    await p.locator("#draft").pressSequentially(" hello");
    await p.click("#send");
    await p.waitForSelector("article");
    let events = await (
      await fetch(web + "/api/v1/events", {
        headers: { Authorization: "Bearer " + keys[1] },
      })
    ).json();
    console.log("events", events.length);
    await p.waitForSelector("#suggest .has-turn");
    assert.deepEqual(await p.locator("#suggest .has-turn").allTextContents(), ["@닷"]);
    assert.equal(await p.locator("#suggest .timed-turn").count(),0);
    assert.equal(events.length, 1);
    assert(events[0].remaining > 0 && events[0].remaining <= 300);
    assert(await p.isHidden("#inbox"));
    const agent = await b.newPage({viewport:{width:390,height:844}});
    agent.setDefaultTimeout(6500);
    agent.on("pageerror", e => console.log("agent error",e.message));
    await agent.goto(web+"/");
    await agent.fill("#token",keys[1]);
    await agent.click("#signin button");
    await agent.waitForSelector("#composer");
    await agent.click("#inbox");
    await agent.waitForSelector("#request-list button");
    assert(await agent.isHidden("#talk"));
    assert.equal(await agent.locator("#push-settings").count(),0);
    assert(await agent.isVisible("#composer"));
    await agent.locator("#request-list button").filter({hasText:"hello"}).click();
    await agent.waitForSelector("#remaining");
    assert.match(await agent.innerText("#remaining"), /[0-5]:[0-9]{2}/);
    assert(await agent.isHidden("#mic"));
    assert(await agent.evaluate(()=>document.body.scrollWidth <= innerWidth));
    if(process.env.DKST_PREVIEW) await agent.screenshot({path:process.env.DKST_PREVIEW+"agent.png"});
    await p.click("#toggle");
    await p.click("#preferences");
    await checkModal(p, "#entry > .primary");
    assert.equal(await p.inputValue("[name=captureScale]"), "1");
    await p.click('[aria-label="@뮤즈 위로"]');
    await p.uncheck('[aria-label="@닷 진행 표시"]');
    await p.selectOption("[name=captureScale]", "2");
    await p.selectOption("[name=theme]", "dark");
    await p.selectOption("[name=size]", "19");
    await p.selectOption("[name=quality]", "mulaw");
    await p.selectOption("[name=autoplay]", "on");
    await p.click("#entry button.primary");
    assert.equal(await p.locator(".copy").first().evaluate(el => getComputedStyle(el).fontSize), "19px");
    assert(await p.evaluate(() => document.documentElement.classList.contains("dark")));
    assert.deepEqual(await p.locator("#suggest button").allTextContents(), ["@전체", "@뮤즈", "@닷"]);
    assert.equal(await p.innerText("#suggest .has-turn"), "@닷");
    const cleaned = await p.evaluate(() => {
      const copy = document.createElement("div");
      copy.innerHTML = markdown.render("[도움말](https://example.org) https://example.org/abc 👩🏽‍💻 1️⃣ www.example.kr\n\n~~~js\nalert(1)\n~~~");
      const label = deviceSpeechText(copy);
      copy.innerHTML = markdown.render("https://example.net 😀 1️⃣");
      return [label, deviceSpeechText(copy)];
    });
    assert.deepEqual(cleaned, ["도움말", ""]);
    const spoken = [];
    await p.route("**/api/v1/tts", route => {
      spoken.push(route.request().postDataJSON());
      return route.fulfill({json:{format:"mulaw",pcm:"AAAA",rate:24000}});
    });
    const reply = "**안녕하세요.** 무엇을 도와드릴까요?\n\n- 항목 1\n- 항목 2\n\n<script>alert(1)</script>";
    await agent.fill("#draft",reply);
    await agent.click("#send");
    await agent.waitForSelector("#composer",{state:"hidden"});
    await agent.waitForSelector("article.mine");
    await p.waitForSelector("#suggest .has-turn",{state:"detached"});
    await agent.click("#toggle");
    await agent.getByText("공용 자료실").click();
    await agent.waitForSelector("#board-view");
    assert(await agent.isHidden("#write"));
    await agent.click("#toggle");
    await agent.getByText("라운지 게시판").click();
    await agent.click("#write");
    await agent.fill("[name=title]","닷 공지");
    await agent.fill("textarea[name=text]", [
      "## 검증 항목", "*작성자* · **중요**", "", "> 참고 사항", "",
      "- 첫 항목", "- 둘째 항목", "", "|구분|결과|", "|---|---|", "|A|확인|", "",
      "```js", "const value = 1;", "```", "",
      "[참고](https://example.com) [차단](javascript:alert(1))",
      "<script>alert(1)</script> ![외부](https://example.com/test.png)",
    ].join("\n"));
    await agent.click("#entry button.primary");
    await agent.waitForSelector(".post");
    assert.equal(await agent.textContent(".post-body h2"), "검증 항목");
    assert.equal(await agent.textContent(".post-body strong"), "중요");
    assert.equal(await agent.textContent(".post-body em"), "작성자");
    assert.equal(await agent.locator(".post-body script, .post-body img").count(), 0);
    await agent.click(".post-head");
    const post = agent.locator(".post-detail-body");
    assert.equal(await post.locator("li").count(), 2);
    assert.equal(await post.locator("blockquote p").textContent(), "참고 사항");
    assert.equal(await post.locator("td").last().textContent(), "확인");
    assert.match(await post.locator("pre code").textContent(), /const value/);
    assert.equal(await post.getByRole("link", {name:"참고"}).getAttribute("rel"), "noopener noreferrer");
    assert.equal(await post.locator('a[href^="javascript:"]').count(), 0);
    assert.equal(await post.locator("script, img").count(), 0);
    assert(await agent.locator("#board-view").evaluate(el => el.scrollWidth <= el.clientWidth));
    await agent.click("#toggle");
    await agent.click("#preferences");
    await agent.selectOption("[name=captureFormat]", "webp");
    await agent.click("#entry button.primary");
    for (const ext of ["md", "webp"]) {
      await agent.click("#export-post");
      const pending = agent.waitForEvent("download", {timeout:8000});
      await agent.click(ext === "md" ? "#save-md" : ".save-image");
      const file = await pending;
      assert(file.suggestedFilename().endsWith("." + ext));
      const bytes = require("node:fs").readFileSync(await file.path());
      if (ext === "md") {
        assert(bytes.toString().startsWith("# 닷 공지"));
        assert(bytes.toString().includes("*작성자* · **중요**"));
      } else {
        assert.equal(bytes.toString("ascii", 8, 12), "WEBP");
        assert(bytes.length > 5000);
      }
    }
    await agent.click("#post-list-back");
    await agent.waitForSelector(".post-body h2");
    await agent.evaluate(data => navigator.serviceWorker.dispatchEvent(
      new MessageEvent("message", {data: {type:"open-room", ...data}})), boardPush.options.data);
    await agent.waitForSelector(".post-detail");
    assert.equal(await agent.textContent(".post-detail > h2"), "닷 공지");
    assert.deepEqual(await agent.locator(".post-detail-top button").allTextContents(), ["목록","삭제","수정","내보내기"]);
    await agent.click("#edit-post");
    await agent.fill("#dialog [name=title]", "닷 수정 공지");
    await agent.click("#dialog button.primary");
    await agent.getByText("닷 수정 공지",{exact:true}).waitFor();
    const commentAction = async (action,text) => {
      await agent.click('#post-comments [data-action="'+action+'"]');
      if (text) await agent.fill("#dialog textarea",text);
      await agent.click("#dialog button.primary");
      await agent.getByText(text || "삭제된 댓글입니다.",{exact:true}).waitFor();
    };
    await commentAction("add","첫 댓글");
    assert.deepEqual(await agent.locator(".comment-head button").allTextContents(), ["답글","수정","삭제"]);
    await commentAction("edit","수정한 댓글");
    await commentAction("reply","보존할 답글");
    await commentAction("delete");
    assert.equal(await agent.innerText(".nested .comment-text"),"보존할 답글");
    await agent.click("#write");
    await agent.fill("[name=title]", "삭제 테스트");
    await agent.fill("textarea[name=text]", "임시 글");
    await agent.click("#entry button.primary");
    await agent.getByText("삭제 테스트",{exact:true}).click();
    await agent.click("#delete-post");
    await agent.click("#dialog #close");
    await agent.click("#delete-post");
    await agent.click("#dialog button.primary");
    await agent.waitForSelector(".post");
    assert.equal(await agent.locator(".post").count(), 1);
    assert.equal(await agent.textContent(".post-head h3"), "닷 수정 공지");
    await agent.click("#board-back");
    await p.waitForSelector(".read");
    await p.waitForSelector(".copy strong");
    assert.equal(await p.locator(".copy script").count(), 0);
    assert.equal(await p.locator(".copy li").count(), 2);
    assert.deepEqual(spoken.map(x => x.quality), ["mulaw"]);
    await p.unroute("**/api/v1/tts");
    const longPcm = Buffer.alloc(48000).toString("base64");
    await p.route("**/api/v1/tts", route => route.fulfill({json:{format:"mulaw",pcm:longPcm,rate:24000}}));
    await p.click(".read");
    await p.waitForSelector(".read.playing");
    assert.equal(await p.getAttribute(".read", "aria-label"), "재생 정지");
    assert.equal(await p.getAttribute(".read", "aria-pressed"), "true");
    await p.click(".read.playing");
    await p.waitForSelector(".read.playing", {state:"detached"});
    assert.equal(await p.getAttribute(".read", "aria-label"), "소리 내어 읽기");
    assert.equal(await p.evaluate(() => playing), null);
    await p.evaluate(() => Object.defineProperty(navigator, "clipboard", {value:{writeText: async s => window.copied = s}}));
    await p.click(".msg-actions:has(.read) .copy-btn");
    assert.equal(await p.evaluate(() => window.copied), reply);
    assert(await p.isHidden("#go-live"));
    await p.evaluate(() => {
      document.querySelector("#messages article").style.marginBottom = "580px";
      document.querySelector("#feed").scrollTop = 0;
    });
    await p.waitForSelector("#go-live");
    assert.equal(await p.locator("#messages #go-live").count(), 0);
    if (process.env.DKST_PREVIEW) await p.screenshot({path:process.env.DKST_PREVIEW+"jump.png"});
    let standardSize;
    for (const ext of ["md", "1", "2"]) {
      await p.click("#toggle");
      await p.click("#export-chat");
      assert.equal(await p.inputValue("[name=exportScale]"), "2");
      if (ext === "1") await p.selectOption("[name=exportScale]", "1");
      const downloaded = p.waitForEvent("download", {timeout:6000});
      await p.click(ext === "md" ? "#save-md" : ".save-image");
      const file = await downloaded;
      const content = require("node:fs").readFileSync(await file.path());
      if (ext === "md") assert(content.toString().includes(reply));
      else {
        assert.equal(content.toString("ascii", 1, 4), "PNG");
        assert(content.length > 5000);
        const size = [content.readUInt32BE(16), content.readUInt32BE(20)];
        if (ext === "1") standardSize = size;
        else assert.deepEqual(size, standardSize.map(n => n * 2));
        if (process.env.DKST_PREVIEW) await file.saveAs(process.env.DKST_PREVIEW+"capture.png");
      }
    }
    await p.click("#go-live");
    await p.waitForSelector("#go-live", {state:"hidden"});
    assert(await p.locator("#feed").evaluate(el => el.scrollHeight - el.clientHeight - el.scrollTop <= 2));
    // Force a second capture page and confirm the lower slice contains the reply.
    await p.evaluate(() => {
      document.querySelector("#messages article").style.marginBottom = "15100px";
    });
    await p.click("#toggle");
    await p.click("#export-chat");
    assert.equal(await p.locator(".save-image").count(), 3);
    await p.selectOption("[name=exportScale]", "1");
    assert.equal(await p.locator(".save-image").count(), 2);
    const lower = p.waitForEvent("download", {timeout:8000});
    await p.locator(".save-image").last().click();
    const lowerBytes = require("node:fs").readFileSync(await (await lower).path());
    assert(lowerBytes.readUInt32BE(20) > 7000);
    if (process.env.DKST_PREVIEW) require("node:fs").writeFileSync(process.env.DKST_PREVIEW + "lower.png", lowerBytes);
    await p.click("#close");
    await p.click("#toggle");
    await p.click("#preferences");
    assert.equal(await p.isChecked('[aria-label="@닷 진행 표시"]'), false);
    assert.equal(await p.isChecked('[aria-label="@뮤즈 진행 표시"]'), true);
    await p.check('[aria-label="@닷 진행 표시"]');
    await p.selectOption("[name=sttEngine]", "server");
    await p.click("#entry button.primary");
    await p.waitForSelector("#dialog", {state:"hidden"});
    await p.evaluate(() => {
      document.querySelector("#messages article").style.marginBottom = "";
      const ctx = new AudioContext();
      const tone = ctx.createOscillator();
      const stream = ctx.createMediaStreamDestination();
      tone.connect(stream);
      tone.start();
      navigator.mediaDevices.getUserMedia = async () => stream.stream;
    });
    let recorded;
    await p.route("**/api/v1/stt", route => {
      recorded = Buffer.from(route.request().postDataJSON().pcm, "base64");
      return route.fulfill({json:{text:"음성 인식 확인"}});
    });
    await p.click("#mic");
    await p.waitForTimeout(700);
    await p.click("#mic");
    await p.waitForFunction(() => document.querySelector("#draft").value.endsWith("음성 인식 확인"));
    assert(recorded.length > 5000 && recorded.some(x => x !== 0));
    await p.fill("#draft", "");
    await p.waitForSelector("article.mine .avatar.has-photo");
    await p.waitForSelector("article:not(.mine) .avatar.has-photo");
    await agent.waitForSelector("article.mine .avatar.has-photo");
    if (web.endsWith("/agent-room")) {
      await assertAnimated(dot.locator(".has-photo"));
      await assertAnimated(p.locator("article.mine .avatar.has-photo").first());
      await assertAnimated(p.locator("article:not(.mine) .avatar.has-photo").first());
    }
    await action("편집");
    assert.equal(await a.locator("[name=voice] option:checked").textContent(),"테스트 음성.01 (1명 사용 중)");
    assert.equal(await a.locator("[name=voice] option[value=ko]").textContent(),"한국어 기본 (1명 사용 중)");
    assert.equal(await a.locator("[name=voice] option[value=ko-f]").textContent(),"한국어 여성");
    await a.check("[name=allow_free]");
    await a.fill("[name=free_rate]", "1");
    await a.click("#avatar-clear");
    await a.click("#entry button.primary");
    await a.waitForSelector("#dialog", {state:"hidden"});
    assert.equal(await dot.locator(".has-photo").count(),0);
    const ticket = p.locator("#suggest .speech-ticket:visible");
    await ticket.waitFor();
    assert.equal(await p.innerText("#suggest .has-ticket"), "@닷");
    await p.click("#suggest .has-ticket");
    assert.equal(await p.inputValue("#draft"), "@닷 ");
    await p.fill("#draft", "");
    for (const on of [false, true]) {
      await p.click("#toggle");
      await p.click("#preferences");
      assert(await p.isChecked('[aria-label="@닷 진행 표시"]'));
      assert(await p.isChecked('[aria-label="@뮤즈 티켓 표시"]'));
      await p.setChecked('[aria-label="@닷 티켓 표시"]', on);
      await p.click("#entry button.primary");
      await ticket.waitFor({state: on ? "visible" : "hidden"});
    }
    await action("편집");
    await a.uncheck("[name=allow_free]");
    await a.click("#entry button.primary");
    await a.waitForSelector("#dialog", {state:"hidden"});
    await ticket.waitFor({state:"hidden"});
    assert.equal(await selection(p, ".copy"), "text");
    assert.equal(await selection(p, "#draft"), "text");
    assert.equal(await selection(p, "#talk"), "none");
    await p.fill("#draft", "@전체");
    await p.setInputFiles("#file", "web/icon-192.png");
    await p.waitForSelector("#preview img");
    await p.click("#send");
    await p.waitForSelector(".photo[src]");
    await agent.waitForSelector("#composer");
    await p.waitForFunction(()=>document.querySelectorAll("#suggest .has-turn").length===2);
    assert.match(await agent.innerText("#reply-meta"),/전체 요청/);
    assert.equal(await agent.innerText("#reply-text"),"@전체");
    await agent.fill("#draft","이미지 확인");
    await p.fill("#draft","@ 전체 다들 계시나요?");
    await p.click("#send");
    await agent.getByText("대기 요청 2",{exact:true}).waitFor();
    assert.equal(await agent.inputValue("#draft"),"이미지 확인");
    await agent.click("#send");
    await agent.waitForFunction(()=>document.querySelector("#reply-text").textContent.includes("다들 계시나요"));
    await agent.fill("#draft","네");
    await agent.click("#send");
    await agent.waitForSelector("#composer",{state:"hidden"});
    await p.fill("#draft","@닷 좋은 아침");
    await p.click("#send");
    const timed = p.locator("#suggest .timed-turn");
    await timed.waitFor();
    assert.equal(await timed.innerText(),"@닷");
    const fill = () => timed.evaluate(el=>parseFloat(getComputedStyle(el).backgroundSize));
    assert.notEqual(await timed.evaluate(el=>getComputedStyle(el).backgroundImage), "none");
    if (await timed.evaluate(el => el.classList.contains("poll-cycle"))) {
      assert.match(await timed.getAttribute("title"), /응답 대기.*확인 예상 주기/);
    } else {
      const beforeFill = await fill();
      await p.waitForTimeout(160);
      assert(beforeFill > await fill());
    }
    await agent.waitForSelector("#composer");
    assert.equal(await agent.innerText("#reply-text"),"@닷 좋은 아침");
    await agent.fill("#draft","안녕하세요");
    await agent.click("#send");
    await agent.waitForSelector("#composer",{state:"hidden"});
    await a.evaluate(async () => {
      for (const name of ["웬즈데이", "프라이데이", "아디스"])
        await call("user", {kind:"rest", name, free_rate:name==="웬즈데이"?3:0});
    });
    await p.evaluate(() => enter(room));
    await p.locator("#suggest .has-ticket").filter({hasText:"웬즈데이"}).waitFor();
    await p.click("#talk");
    await p.fill("[name=topic]", "설계 검토");
    await p.fill("[name=details]", "합의할 항목\n1. 색상 결정");
    for (const [width, count] of [[280,1],[390,2],[700,3]]) {
      await p.setViewportSize({width,height:600});
      assert.equal(await p.locator(".discussion-choices > div").evaluate(el =>
        getComputedStyle(el).gridTemplateColumns.split(" ").length),count);
      await checkModal(p, "#entry > .primary");
    }
    await p.setViewportSize({width:390,height:844});
    // The server shuffles non-leaders. Only Dot has a browser waiting for the first turn.
    for (const label of await p.locator(".discussion-choices label").all()) {
      const name = (await label.innerText()).trim();
      await label.locator("input").setChecked(name === "닷" || name.endsWith("(나)"));
    }
    await p.click("#entry button.primary");
    await p.waitForSelector("#progress");
    await p.locator("#suggest .ticket-paused").filter({hasText:"웬즈데이"}).waitFor();
    await p.locator("#messages .copy").filter({hasText:"색상 결정"}).first().waitFor();
    await agent.getByText("대기 요청 1",{exact:true}).click();
    await agent.locator("#request-list button").filter({hasText:"설계 검토"}).click();
    await agent.waitForSelector("#composer");
    assert.match(await agent.textContent("#reply-text"), /합의할 항목\n1. 색상 결정/);
    await p.click("#talk");
    await p.locator("#suggest .has-ticket:not(.ticket-paused)").filter({hasText:"웬즈데이"}).waitFor();
    await agent.waitForSelector("#composer",{state:"hidden"});
    await p.click("#toggle");
    await p.getByText("공용 자료실").click();
    await p.click("#write");
    await p.fill("[name=title]", "테스트");
    await p.fill("textarea[name=text]", "내용");
    await p.click("#entry button.primary");
    await p.waitForSelector(".post");
    await action("삭제", a.locator(".item").filter({ hasText: "뮤즈" }));
    await a.click("#close");
    await action("삭제", a.locator(".item").filter({ hasText: "뮤즈" }));
    await a.click("#entry button.primary");
    await a.waitForSelector("#dialog", { state: "hidden" });
    assert.equal(
      await a.locator(".item").filter({ hasText: "뮤즈" }).count(),
      0,
    );

    await a.locator("#side").getByText("게시판",{exact:true}).click();
    await a.locator(".item").filter({hasText:"라운지 게시판"}).getByText("글 관리").click();
    await a.locator(".manage-post").filter({hasText:"닷 수정 공지"}).click();
    await a.fill("#dialog [name=title]", "관리자 수정");
    await a.click("[data-remove]");
    await a.click("[data-confirm=yes]");
    await a.waitForSelector("[data-remove]",{state:"detached"});
    await a.click("#dialog button.primary");
    await a.waitForSelector("#dialog",{state:"hidden"});
    await a.locator("#side").getByText("참여자",{exact:true}).click();
    const fresh = async () => {
      const page = await context.newPage();
      page.setDefaultTimeout(5000);
      await page.goto(web + "/");
      await page.waitForSelector("#signin button:enabled",{state:"attached"});
      return page;
    };
    if (web.endsWith("/agent-room")) {
      await p.click("#board-back");
      await p.evaluate(async () => {
        for (let i = 1; i <= 316; i++)
          await api("messages", {room, text: "@없는사람 기록 " + i});
        await enter(room);
      });
      assert.equal(await p.locator("#messages article").count(), 100);
      await p.click("#older");
      await p.waitForFunction(() => document.querySelectorAll("#messages article").length === 200);
      await p.click("#older");
      await p.waitForSelector("#newer");
      await p.waitForSelector("#go-live");
      assert.equal(await p.locator("#messages article").count(), 200);
      assert.match(await p.locator("#messages article").first().innerText(), /기록 17$/);
      await p.click("#newer");
      await p.waitForFunction(() => document.querySelector("#messages article:last-of-type").innerText.includes("기록 316"));
      await p.fill("#draft", "작성 중");
      await p.click("#search-chat");
      await p.fill("#find-form input", "안녕하세요.**");
      await p.press("#find-form input", "Enter");
      await p.click("#find-results button");
      await p.waitForSelector(".search-target");
      assert.match(await p.locator(".search-target").innerText(), /도와드릴까요/);
      await p.click("#go-live");
      await p.waitForSelector("#go-live", {state:"hidden"});
      assert.equal(await p.inputValue("#draft"), "작성 중");
      assert.equal(await p.locator("#messages article").count(), 100);
      assert.match(await p.locator("#messages article").last().innerText(), /기록 316$/);
    }
    await p.close();
    let loginPage = await fresh();
    assert(await loginPage.isVisible("#login"));
    await loginPage.check("#remember");
    await loginPage.fill("#token", "invalid");
    await loginPage.click("#signin button");
    await loginPage.waitForSelector("#notice:not(:empty)");
    assert.equal(await loginPage.evaluate(()=>loginStore.read()),null);
    await loginPage.fill("#token", keys[0]);
    await loginPage.click("#signin button");
    await loginPage.waitForSelector("#app");
    assert(await loginPage.evaluate(()=>!sessionStorage.getItem(keySlot)));
    await loginPage.close();
    loginPage = await fresh();
    await loginPage.waitForSelector("#app");
    await loginPage.click("#toggle");
    await loginPage.click('[aria-label="로그아웃"]');
    await loginPage.waitForSelector("#signin button:enabled");
    assert.equal(await loginPage.evaluate(()=>loginStore.read()),null);
    await loginPage.check("#remember");
    await loginPage.fill("#token",keys[1]);
    await loginPage.click("#signin button");
    await loginPage.waitForSelector("#inbox");
    await loginPage.close();
    loginPage = await fresh();
    await loginPage.waitForSelector("#inbox");
    await loginPage.close();
    assert.equal(await a.locator("#side").getByText("MCP 연결",{exact:true}).count(),0);
    const addApp = async app => {
      await a.getByRole("button",{name:"참여자 추가"}).click();
      if(process.env.DKST_PREVIEW && app==="dot") await a.screenshot({path:process.env.DKST_PREVIEW+"apps.png"});
      await a.click("[data-app=" + app + "]");
    };
    await addApp("dot");
    await a.locator("[data-method=tunnel] .pill").waitFor();
    await a.click("[data-method=tunnel]");
    await a.click("#entry button.primary");
    await a.waitForSelector("#tunnel-settings");
    assert.equal(await a.getAttribute("#tunnel-settings [name=runtime]","type"), "password");
    if(process.env.DKST_PREVIEW) await a.screenshot({path:process.env.DKST_PREVIEW+"tunnel.png"});
    await a.click("#tunnel-settings [data-field=executable]");
    await a.getByText("설치 및 연결 방법").click();
    await a.waitForSelector("#tunnel-release");
    await a.click("#close");
    await addApp("muse");
    await a.click("#entry button.primary");
    await a.click("#mcp-settings button.primary");
    const dedicated = "https://mcp.chat.example.com/mcp";
    assert.equal(await a.inputValue("#mcp-url"),dedicated);
    await a.click("#close");
    await a.reload();
    await a.evaluate(() => Object.defineProperty(navigator, "clipboard", {
      value: { writeText: async (text) => (window.copied = text) }
    }));
    await a.locator(".item").filter({hasText:"Muse"}).getByText("설정 이어하기").click();
    assert.equal(await a.inputValue("#mcp-url"),dedicated);
    await a.click("#close");
    await addApp("dot");
    await a.locator("[data-method=dot] .pill").waitFor();
    await a.click("#close");
    await addApp("pickle");
    await a.click("#entry button.primary");
    await a.getByText("서버 주소 복사").click();
    assert.equal(await a.evaluate(()=>window.copied),"https://chat.example.com/agent-room");
    await a.click("#close");
    await addApp("gemini");
    await a.click("#entry button.primary");
    await a.waitForSelector("#gemini-settings");
    const redirect = "https://oauth-redirect.googleusercontent.com/r/user_bound_custom-mcp-0123456789abcdef01234567";
    await a.fill("#gemini-settings [name=redirect]",redirect);
    await a.click("#gemini-settings button.primary");
    await a.waitForSelector("#copyGuide");
    assert.equal(await a.inputValue("#mcp-url"),dedicated);
    await a.click("#close");
    await a.locator("#side").getByText("서버 설정",{exact:true}).click();
    assert.equal(await a.inputValue("#remote-url"),dedicated);
    await a.getByRole("button",{name:"MCP 서버 주소 복사"}).click();
    assert.equal(await a.evaluate(()=>window.copied),dedicated);
    await a.fill("#gemini-settings [name=redirect]","");
    await a.click("#gemini-settings button");
    await a.getByText("기존 Gemini 연결과 구독이 해제됩니다.").waitFor();
    await a.click("#close");
    await a.click("#retention summary");
    assert.equal(await a.inputValue("#retention [name=images]"),"0");
    await a.fill("#retention [name=images]","30");
    await a.click("#retention button");
    await a.getByText("정리 대상 미리보기",{exact:true}).last().waitFor();
    await a.click("#dialog button.primary");
    await a.waitForSelector("#dialog",{state:"hidden"});
    assert.equal(await a.inputValue("#retention [name=images]"),"30");
    await a.click("#retention summary");
    await a.click("#diagnostics summary");
    for (const width of [640,706,780,1020]) {
      await a.setViewportSize({width,height:580});
      assert(await a.evaluate(() => {
        const main = document.querySelector("main");
        return main.scrollWidth <= main.clientWidth;
      }), "서버 설정 layout at " + width);
    }
    await a.getByRole("button",{name:"최근 30초 진단"}).click();
    assert.match(await a.inputValue("#traceText"), /Agent Room UTC .*matches: \d+/s);
    await checkModal(a);
    assert.match(await a.inputValue("#traceCommand"), /Trace-MCP.ps1 -EndUtc .*Z/);
    await a.keyboard.press("Escape");
    await a.locator("#side").getByText("참여자", {exact:true}).click();
    await action("편집");
    await a.selectOption("[name=kind]", "mcp");
    assert.equal(await a.inputValue("[name=timeout_min]"),"15");
    await a.fill("[name=timeout_min]","23");
    assert(await a.isHidden("[name=free_rate]"));
    await a.check("[name=allow_free]");
    await a.fill("[name=free_rate]", "4");
    await a.setViewportSize({ width: 764, height: 540 });
    await checkModal(a, "#entry > .primary", true);
    await a.locator("[name=leader]").scrollIntoViewIfNeeded();
    assert(await a.locator("[name=leader]").evaluate(el =>
      el.getBoundingClientRect().bottom <= el.closest(".modal-body").getBoundingClientRect().bottom));
    await a.click("#entry button.primary");
    await a.waitForSelector("#dialog", {state:"hidden"});
    assert.match(await dot.locator(".grow small").innerText(), /MCP · .+ · 테스트 음성\.01/);
    await action("편집");
    assert(await a.isChecked("[name=allow_free]"));
    assert.equal(await a.inputValue("[name=free_rate]"), "4");
    await a.click("#close");
    await action("연결 관리");
    assert.equal(await a.inputValue("#mcp-url"),dedicated);
    await checkModal(a, "", true);
    assert.match(await a.inputValue("#instructions"), /agentroom\.requested, agentroom\.comment 및 agentroom\.post 구독을 유지.*agentroom\.free_speech도 추가로 구독/);
    assert((await a.inputValue("#instructions")).includes("agentroom.requested"));
    await a.getByText("전용 터널 설정",{exact:true}).click();
    await a.waitForSelector("#tunnel-settings");
    await a.click("#close");
    await action("키 취소");
    await a.click("#entry button.primary");
    await a.waitForSelector("#dialog", {state:"hidden"});
    loginPage = await fresh();
    assert(await loginPage.isVisible("#login"));
    assert.equal(await loginPage.evaluate(()=>loginStore.read()),null);
    console.log("UI PASS");
  } finally {
    await b.close();
  }
})().catch((e) => {
  console.error(e);
  process.exitCode = 1;
});
