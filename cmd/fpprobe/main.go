// fpprobe 讓容器裡的 Chrome 開幾個瀏覽器指紋檢測站，存下截圖與頁面文字，
// 再直接讀出 FB 這類網站最常拿來判斷的指紋欄位。不碰 FB。
//
// 跟 collector 走同一個 browser.Connect，量到的就是 FB 看到的樣子。
//
//	docker cp fpprobe fbwatch-collector-1:/tmp/ && docker exec fbwatch-collector-1 /tmp/fpprobe
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"fbwatch/internal/browser"
)

var sites = []struct{ name, url string }{
	{"sannysoft", "https://bot.sannysoft.com/"},
	{"creepjs", "https://abrahamjuliot.github.io/creepjs/"},
	{"webgl", "https://browserleaks.com/webgl"},
	{"pixelscan", "https://pixelscan.net/"},
}

const summaryJS = `async () => {
  const out = {};
  const n = navigator;
  out.userAgent = n.userAgent;
  out.platform = n.platform;
  out.webdriver = n.webdriver;
  out.languages = n.languages;
  out.hardwareConcurrency = n.hardwareConcurrency;
  out.deviceMemory = n.deviceMemory;
  out.plugins = n.plugins.length;
  out.maxTouchPoints = n.maxTouchPoints;
  out.timezone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  out.screen = [screen.width, screen.height, screen.colorDepth, devicePixelRatio];
  out.window = [outerWidth, outerHeight, innerWidth, innerHeight];
  try {
    out.uaData = await n.userAgentData.getHighEntropyValues(
      ["platform","platformVersion","architecture","bitness","model","fullVersionList"]);
  } catch (e) { out.uaData = String(e); }
  for (const kind of ["webgl", "webgl2"]) {
    try {
      const gl = document.createElement("canvas").getContext(kind);
      if (!gl) { out[kind] = null; continue; }
      const ext = gl.getExtension("WEBGL_debug_renderer_info");
      out[kind] = ext ? [gl.getParameter(ext.UNMASKED_VENDOR_WEBGL), gl.getParameter(ext.UNMASKED_RENDERER_WEBGL)]
                      : [gl.getParameter(gl.VENDOR), gl.getParameter(gl.RENDERER)];
    } catch (e) { out[kind] = String(e); }
  }
  try { out.gpuAdapter = !!(n.gpu && await n.gpu.requestAdapter()); } catch (e) { out.gpuAdapter = String(e); }
  try {
    const fonts = ["Arial","Segoe UI","Calibri","Microsoft JhengHei","PingFang TC","Helvetica Neue","Noto Sans CJK TC","DejaVu Sans","Liberation Sans","Ubuntu"];
    out.fonts = fonts.filter(f => document.fonts.check("12px \"" + f + "\""));
  } catch (e) { out.fonts = String(e); }
  // CreepJS「like headless」的各項檢查，true 代表看起來像無頭瀏覽器。
  // 有些在一般 Linux 桌機上本來就是 true（沒有 Web Share、Contacts 等 API），
  // 要看的是其中可以改的那幾項。
  const lh = {};
  lh.noChrome = !("chrome" in window);
  lh.noPlugins = n.plugins.length === 0;
  lh.noMimeTypes = n.mimeTypes.length === 0;
  lh.notificationDenied = typeof Notification !== "undefined" && Notification.permission === "denied";
  try {
    const st = await n.permissions.query({ name: "notifications" });
    lh.permissionsBug = lh.notificationDenied && st.state === "prompt";
  } catch (e) { lh.permissionsBug = String(e); }
  lh.prefersLight = matchMedia("(prefers-color-scheme: light)").matches;
  lh.uaDataBlank = !n.userAgentData || n.userAgentData.brands.length === 0;
  lh.pdfDisabled = !n.pdfViewerEnabled;
  lh.noTaskbar = screen.height === screen.availHeight && screen.width === screen.availWidth;
  lh.viewportIsScreen = innerWidth === screen.width && outerHeight === screen.height;
  lh.noWebShare = !("share" in n);
  lh.noContentIndex = !("ContentIndex" in window);
  lh.noContactsManager = !("contacts" in n);
  lh.noDownlinkMax = !(n.connection && "downlinkMax" in n.connection);
  out.likeHeadless = lh;
  return out;
}`

func main() {
	cdp := flag.String("cdp", "http://127.0.0.1:9222", "Chrome CDP 端點")
	dir := flag.String("out", "/tmp/fp", "輸出目錄")
	flag.Parse()
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		log.Fatal(err)
	}

	b := browser.Connect(*cdp)
	page := b.MustPage("https://example.com/") // 安全環境下 navigator.gpu、userAgentData 才讀得到
	page.MustWaitLoad()
	defer page.MustClose()

	res, err := page.Timeout(30 * time.Second).Eval(summaryJS)
	if err != nil {
		log.Fatalf("讀指紋失敗: %v", err)
	}
	pretty, _ := json.MarshalIndent(res.Value.Val(), "", "  ")
	_ = os.WriteFile(filepath.Join(*dir, "summary.json"), pretty, 0o644)
	fmt.Println(string(pretty))

	for _, s := range sites {
		p := page.Timeout(90 * time.Second)
		if err := p.Navigate(s.url); err != nil {
			log.Printf("[%s] 開啟失敗: %v", s.name, err)
			continue
		}
		_ = p.WaitLoad()
		time.Sleep(15 * time.Second) // 這些站的檢測是載入後才非同步跑完
		if img, err := page.Screenshot(true, nil); err == nil {
			_ = os.WriteFile(filepath.Join(*dir, s.name+".png"), img, 0o644)
		}
		if txt, err := page.Eval(`() => document.body.innerText`); err == nil {
			_ = os.WriteFile(filepath.Join(*dir, s.name+".txt"), []byte(txt.Value.Str()), 0o644)
		}
		log.Printf("[%s] 完成", s.name)
	}
}
