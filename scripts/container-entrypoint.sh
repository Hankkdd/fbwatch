#!/usr/bin/env bash
# collector 容器的入口：把瀏覽器工作階段拉起來，然後常駐。
#
# 抓取本身由 `docker compose exec collector /app/collect` 觸發（Stage 2c），
# Stage 3 會換成常駐 daemon。
#
# 解析度與 profile 路徑不要改 —— 兩者都是指紋組成。
set -euo pipefail

DISPLAY_NUM=":99"
RES="1920x1080x24"
PROFILE_DIR="/profile"
DEBUG_PORT="9222"
VNC_PORT="5999"
WEB_PORT="6080"

mkdir -p "${PROFILE_DIR}"

N="${DISPLAY_NUM#:}"

# Docker 重啟容器沿用同一個可寫層，/tmp 不會被清空。
# 上一輪留下的 X lock 會讓 Xvfb 永遠起不來，變成無限重啟迴圈 ——
# 原本只是 Chrome 崩潰，卻會惡化成整個工作階段再也拉不起來。
rm -f "/tmp/.X${N}-lock" "/tmp/.X11-unix/X${N}"

# Chrome 上次非正常結束會留下鎖，導致 profile 開不起來
rm -f "${PROFILE_DIR}/SingletonLock" "${PROFILE_DIR}/SingletonCookie" "${PROFILE_DIR}/SingletonSocket"

echo "starting Xvfb ${DISPLAY_NUM} (${RES})"
Xvfb "${DISPLAY_NUM}" -screen 0 "${RES}" -nolisten tcp &

# 明確等待 socket 出現，不要用 sleep 猜。
# Xvfb 起不來就直接失敗，否則後面每個元件都會噴一大串誤導性的錯誤。
for _ in $(seq 40); do
  [ -S "/tmp/.X11-unix/X${N}" ] && break
  sleep 0.25
done
if [ ! -S "/tmp/.X11-unix/X${N}" ]; then
  echo "FATAL: Xvfb 未能在 ${DISPLAY_NUM} 上啟動" >&2
  exit 1
fi

# 沒有 WM 的話 Chrome 視窗拿不到鍵盤焦點，登入時會打不了字
echo "starting openbox"
DISPLAY="${DISPLAY_NUM}" openbox &
sleep 1

# 工作列。沒有的話 screen.availHeight 等於 screen.height，這是無頭瀏覽器與
# 虛擬螢幕的典型特徵（CreepJS 的 noTaskbar）；真人的桌面幾乎都有工作列或 dock 佔掉一塊。
# tint2 會向 WM 宣告它佔用的區域，Chrome 最大化時就會避開它。
echo "starting tint2"
DISPLAY="${DISPLAY_NUM}" tint2 >/dev/null 2>&1 &
sleep 1

auth=(-nopw)
if [ -n "${VNC_PASSWORD:-}" ]; then
  mkdir -p "$HOME/.vnc"
  x11vnc -storepasswd "${VNC_PASSWORD}" "$HOME/.vnc/passwd" >/dev/null 2>&1
  auth=(-rfbauth "$HOME/.vnc/passwd")
else
  echo "WARNING: 未設 VNC_PASSWORD，noVNC 將無密碼" >&2
fi

echo "starting x11vnc"
x11vnc -display "${DISPLAY_NUM}" -rfbport "${VNC_PORT}" -localhost \
       "${auth[@]}" -forever -quiet -bg

echo "starting noVNC on ${WEB_PORT}"
websockify --web=/usr/share/novnc "0.0.0.0:${WEB_PORT}" "localhost:${VNC_PORT}" &

# 顯示卡。沒有 GPU 時 Chrome 完全沒有 WebGL，這在指紋上很顯眼：
# 真人的瀏覽器幾乎都有，沒有的多半是無頭瀏覽器或虛擬機。
# compose.gpu.yaml 會把 NVIDIA 顯示卡接進來並設 FBWATCH_CHROME_GPU=vulkan。
# 2026-12-06 在 GB10 上實測只有 ANGLE 走 Vulkan 讀得到真實硬體：
# 走 GL 會落到 llvmpipe（軟體繪圖），走 EGL 缺 libEGL 直接失敗，SwiftShader 是常見的虛擬機特徵。
gpu_flags=()
case "${FBWATCH_CHROME_GPU:-}" in
  vulkan) gpu_flags=(--ignore-gpu-blocklist --use-angle=vulkan --enable-features=Vulkan) ;;
  "") ;;
  *) echo "FATAL: FBWATCH_CHROME_GPU 只接受 vulkan 或留空，收到 ${FBWATCH_CHROME_GPU}" >&2; exit 1 ;;
esac

echo "starting Chrome ${gpu_flags[*]}"
DISPLAY="${DISPLAY_NUM}" google-chrome \
  "${gpu_flags[@]}" \
  --user-data-dir="${PROFILE_DIR}" \
  --remote-debugging-port="${DEBUG_PORT}" \
  --start-maximized \
  --lang=zh-TW \
  --no-first-run \
  --no-default-browser-check \
  --disable-session-crashed-bubble \
  about:blank &

echo
echo "ready. 首次使用請開 noVNC 登入 Facebook。"

if [ "${FBWATCH_LOOP:-0}" = "1" ]; then
  echo "starting collect loop"
  sleep 5
  /app/collect -loop &
fi

wait -n
