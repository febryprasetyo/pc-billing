const TOKEN_KEY = "pc_billing_token";

// Token QR hanya disimpan di memori dan langsung dihapus dari address bar.
let qrToken = new URLSearchParams(location.search).get("qr") || "";
if (location.search) history.replaceState({}, "", "/");

const el = (id) => document.getElementById(id);
const pairCard = el("pairCard");
const mainApp = el("mainApp");
const lockedCard = el("lockedCard");
const toastEl = el("toast");

const OFFLINE_DELAY = 2500; // putus sebentar tidak langsung mengganti layar
const WAKE_TIMEOUT = 45000;
const BOOT_TIMEOUT = 120000; // menyala dari mati, termasuk masuk ke Windows
const REQUEST_TIMEOUT = 8000; // PC yang tidur tidak menjawab dan tidak memutus sambungan
const SLEEP_GRACE = 6000; // jeda sebelum menyambung lagi setelah PC ditidurkan
const SHUTDOWN_GRACE = 15000;
const LOW_SECONDS = 300;

let connected = false;
let wolAvailable = false;
let serverReachable = true;
let waking = false;
let resting = ""; // "sleep" atau "off" bila aplikasi ini yang menidurkan atau mematikan PC
let dropSocket = null;
let state = {
  timer: { state: "IDLE", remaining_seconds: 0, total_seconds: 0 },
  audio: { volume: 50, muted: false },
  overlay_locked: false,
};
let toastTimer = null;
let offlineTimer = null;
let wakeTimer = null;
let volDebounce = null;
let volDrag = null;

function showToast(msg) {
  toastEl.textContent = msg;
  toastEl.classList.remove("hidden");
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => toastEl.classList.add("hidden"), 3500);
}

function getToken() {
  return localStorage.getItem(TOKEN_KEY) || "";
}

// ---- Sambungan ----

function setConnected(ok) {
  connected = ok;
  el("connChip").classList.toggle("online", ok);
  document.querySelectorAll("#views button, #views input, #btnPower").forEach((node) => {
    node.disabled = !ok;
  });
  if (ok) {
    clearTimeout(offlineTimer);
    offlineTimer = null;
    resting = "";
    stopWaking();
    el("connText").textContent = "Terhubung";
    showOffline(false);
  } else if (el("offlineView").classList.contains("hidden")) {
    el("connText").textContent = "Menyambungkan";
    // HP yang belum terpasang tidak punya layar ini, dan lembar kameranya tidak boleh ikut tertutup.
    if (!offlineTimer && getToken()) offlineTimer = setTimeout(() => showOffline(true), OFFLINE_DELAY);
  } else {
    checkGatewayStatus(); // dicek ulang selama PC tidur, supaya tombolnya tidak hilang
  }
}

function showOffline(offline) {
  el("offlineView").classList.toggle("hidden", !offline);
  el("views").classList.toggle("hidden", offline);
  el("tabs").classList.toggle("hidden", offline);
  el("btnPower").classList.toggle("hidden", offline);
  if (offline) closeSheets();
  if (offline) {
    el("connText").textContent = "Tidak terhubung";
    renderOffline();
    checkGatewayStatus();
  }
}

function renderOffline() {
  const asleep = resting === "sleep";
  let title = { sleep: "PC sedang tidur", off: "PC sudah dimatikan" }[resting] || "PC sedang tidur atau mati";
  let text = asleep
    ? "Halaman ini tersambung sendiri begitu PC bangun."
    : "Halaman ini tersambung sendiri setelah PC menyala dan masuk ke Windows.";
  if (!serverReachable) {
    title = "Tidak ada sambungan";
    text = "Pastikan HP memakai Wi-Fi rumah.";
  } else if (waking) {
    title = asleep ? "Membangunkan PC" : "Menyalakan PC";
    text = asleep
      ? "Biasanya perlu beberapa detik."
      : "Bisa perlu satu menit. Kalau PC meminta PIN, masuk dulu ke Windows.";
  }
  el("offlineTitle").textContent = title;
  el("offlineText").textContent = text;
  el("offlineBadge").classList.toggle("busy", waking);
  el("btnWake").classList.toggle("hidden", !wolAvailable || !serverReachable || !getToken());
  el("btnWake").disabled = waking;
  el("wakeLabel").textContent = waking ? "Menunggu PC" : asleep ? "Bangunkan PC" : "Nyalakan PC";
}

// Tombol daya langsung tampil, tanpa menunggu sambungan ke PC yang tidur terputus sendiri.
function showResting(kind) {
  resting = kind;
  dropSocket?.(kind === "off" ? SHUTDOWN_GRACE : SLEEP_GRACE);
  clearTimeout(offlineTimer);
  showOffline(true);
}

async function checkGatewayStatus() {
  try {
    const res = await fetch("/api/gateway/status", { cache: "no-store", signal: AbortSignal.timeout(REQUEST_TIMEOUT) });
    serverReachable = true;
    const data = res.ok ? await res.json() : {};
    wolAvailable = Boolean(data.gateway && data.wol_configured);
  } catch (_) {
    serverReachable = false;
  }
  renderOffline();
}

function stopWaking() {
  waking = false;
  clearTimeout(wakeTimer);
}

el("btnWake").addEventListener("click", async () => {
  try {
    await api("/api/wake");
  } catch (err) {
    showToast(err.message);
    return;
  }
  waking = true;
  renderOffline();
  wakeTimer = setTimeout(() => {
    stopWaking();
    renderOffline();
    showToast(
      resting === "sleep"
        ? "PC belum merespons. Coba lagi atau bangunkan langsung di PC."
        : "PC belum tersambung. Kalau sudah menyala, masuk dulu ke Windows."
    );
  }, resting === "sleep" ? WAKE_TIMEOUT : BOOT_TIMEOUT);
});

async function api(path, method = "POST", body = null) {
  const headers = { Authorization: `Bearer ${getToken()}` };
  const opts = { method, headers, signal: AbortSignal.timeout(REQUEST_TIMEOUT) };
  if (body !== null) {
    headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  let res;
  try {
    res = await fetch(path, opts);
  } catch (err) {
    if (err.name === "TimeoutError") throw new Error("PC tidak merespons.");
    throw new Error("Tidak ada sambungan. Pastikan HP memakai Wi-Fi rumah.");
  }
  if (res.status === 401) {
    localStorage.removeItem(TOKEN_KEY);
    showPairing();
    throw new Error("Akses HP ini sudah dicabut");
  }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    throw new Error(data.error || "Permintaan gagal");
  }
  return data;
}

// Mengirim perintah dan menampilkan pesan bila gagal.
async function command(path, body = null, done = "") {
  navigator.vibrate?.(10);
  try {
    const data = await api(path, "POST", body);
    if (data.timer) render(data);
    if (done) showToast(done);
    return data;
  } catch (err) {
    showToast(err.message);
    return null;
  }
}

function connectWS() {
  const token = getToken();
  if (!token) {
    showPairing();
    return;
  }
  showOnly(mainApp);
  const proto = location.protocol === "https:" ? "wss:" : "ws:";
  const socket = new WebSocket(`${proto}//${location.host}/ws?token=${encodeURIComponent(token)}`);

  const connectTimer = setTimeout(() => {
    if (socket.readyState === WebSocket.CONNECTING) drop();
  }, 3000);

  let heartbeatTimer = null;
  let opened = false;
  const resetHeartbeat = () => {
    clearTimeout(heartbeatTimer);
    heartbeatTimer = setTimeout(() => {
      if (socket.readyState === WebSocket.OPEN) drop();
    }, 5000);
  };

  socket.onopen = () => {
    if (ended) return;
    opened = true;
    clearTimeout(connectTimer);
    setConnected(true);
    resetHeartbeat();
  };
  socket.onmessage = (ev) => {
    if (ended) return;
    resetHeartbeat();
    try {
      render(JSON.parse(ev.data));
    } catch (_) {}
  };
  // close() saja bisa menunggu lama jawaban PC yang sudah tidur, jadi putusnya ditangani saat itu juga.
  let ended = false;
  const drop = (retryDelay) => {
    finish(1006, retryDelay);
    socket.close();
  };
  dropSocket = drop;
  const finish = (code, retryDelay = 2000) => {
    if (ended) return;
    ended = true;
    clearTimeout(connectTimer);
    clearTimeout(heartbeatTimer);
    if (code === 4401) {
      localStorage.removeItem(TOKEN_KEY);
      showPairing();
      return;
    }
    setConnected(false);
    // Penolakan token saat menyambung tidak terlihat di WebSocket; api() menanganinya bila 401.
    if (!opened) api("/api/state", "GET").catch(() => {});
    setTimeout(() => {
      if (getToken()) connectWS();
    }, retryDelay);
  };
  socket.onclose = (ev) => finish(ev.code);
  socket.onerror = () => socket.close();
}

// ---- Layar dan tab ----

function showOnly(card) {
  [lockedCard, pairCard, mainApp].forEach((node) => node.classList.toggle("hidden", node !== card));
  if (card !== mainApp) closeSheets();
}

function closeSheets() {
  document.querySelectorAll("dialog[open]").forEach((d) => d.close("no"));
}

function activeTab() {
  return document.querySelector("#tabs [aria-current]");
}

el("tabs").addEventListener("click", (ev) => {
  const tab = ev.target.closest("button");
  if (!tab || tab === activeTab()) return;
  activeTab().removeAttribute("aria-current");
  tab.setAttribute("aria-current", "page");
  document.querySelectorAll(".view").forEach((v) => v.classList.toggle("hidden", v.id !== `view-${tab.dataset.view}`));
  scrollTo(0, 0);
});

function showLocked(title, text) {
  clearTimeout(offlineTimer);
  offlineTimer = null;
  qrToken = "";
  el("pairPassword").value = "";
  el("lockedTitle").textContent = title;
  el("lockedText").textContent = text;
  showOnly(lockedCard);
}

function showInvalidQR() {
  showLocked("QR Code Tidak Berlaku", "QR Code tidak valid atau sudah kedaluwarsa, silakan scan ulang dari PC.");
}

// ---- Pairing ----

// HP tanpa token: form password hanya muncul setelah PC menyatakan QR-nya valid.
async function showPairing() {
  if (!qrToken) {
    scanLog(`layar scan tampil, ${navigator.userAgent.match(/OS [\d_]+|Android \d+/)?.[0] || "lainnya"}`);
    showLocked(
      "Perangkat Belum Terdaftar",
      "Buka menu Pasangkan HP di PC, lalu scan QR Code yang tampil di sana."
    );
    return;
  }
  let valid;
  try {
    const res = await fetch(`/api/pair/check?qr=${encodeURIComponent(qrToken)}`, { cache: "no-store" });
    if (!res.ok) throw new Error();
    valid = (await res.json()).valid === true;
  } catch (_) {
    scanLog("cek QR gagal: PC tidak terjangkau");
    showLocked("PC Tidak Terjangkau", "Pastikan PC menyala dan HP memakai Wi-Fi rumah, lalu scan ulang QR Code dari PC.");
    return;
  }
  if (!valid) {
    scanLog("QR sudah tidak berlaku");
    showInvalidQR();
    return;
  }
  showOnly(pairCard);
  el("pairName").focus();
}

// ---- Scan QR Code ----

let scanStream = null;
let scanHint = null;

// Mencatat langkah scan di server supaya kegagalan di HP bisa ditelusuri. Token dan isi QR tidak dikirim.
function scanLog(step) {
  const mode = `${navigator.standalone || matchMedia("(display-mode: standalone)").matches ? "pwa" : "browser"} ${location.protocol}`;
  fetch("/api/gateway/scan-log", { method: "POST", body: `${mode} ${step}`.slice(0, 200), keepalive: true }).catch(() => {});
}

addEventListener("error", (ev) => {
  if (!getToken()) scanLog(`error ${ev.message} baris ${ev.lineno}`);
});

function loadScanner() {
  if (window.jsQR) return Promise.resolve();
  return new Promise((resolve, reject) => {
    const script = document.createElement("script");
    script.src = "/vendor/jsqr.js?v=11";
    script.onload = resolve;
    script.onerror = () => {
      script.remove();
      reject(new Error("Pemindai gagal dimuat"));
    };
    document.head.append(script);
  });
}

// Membaca QR dari kotak tengah gambar (crop) atau seluruh gambar, diperkecil ke ukuran size.
function readQR(source, width, height, size, crop) {
  const w = crop ? Math.min(width, height) : width;
  const h = crop ? w : height;
  const scale = Math.min(1, size / Math.max(w, h));
  const canvas = document.createElement("canvas");
  canvas.width = Math.round(w * scale);
  canvas.height = Math.round(h * scale);
  const ctx = canvas.getContext("2d", { willReadFrequently: true });
  ctx.imageSmoothingQuality = "high";
  ctx.drawImage(source, (width - w) / 2, (height - h) / 2, w, h, 0, 0, canvas.width, canvas.height);
  const img = ctx.getImageData(0, 0, canvas.width, canvas.height);
  return jsQR(img.data, img.width, img.height)?.data || "";
}

// Hanya token yang diambil. Alamat di dalam QR tidak pernah dibuka.
function tokenFromQR(text) {
  try {
    return new URL(text).searchParams.get("qr") || "";
  } catch (_) {
    return "";
  }
}

function useScannedToken(token) {
  scanLog("QR terbaca");
  qrToken = token;
  showPairing();
}

function scanFailed(text) {
  clearTimeout(scanHint);
  el("scanVideo").classList.add("hidden");
  el("scanText").textContent = text;
}

// PWA di iPhone kadang memberi video yang hitam atau tidak berjalan, tanpa pesan error.
function hasPicture(video) {
  if (!video.videoWidth || video.readyState < 2) return false;
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = 16;
  const ctx = canvas.getContext("2d");
  ctx.drawImage(video, 0, 0, 16, 16);
  return ctx.getImageData(0, 0, 16, 16).data.some((v, i) => i % 4 !== 3 && v > 24);
}

async function scanLive() {
  const sheet = el("scanSheet");
  const video = el("scanVideo");
  video.classList.remove("hidden");
  el("scanText").textContent = "Arahkan kamera ke QR Code di layar PC.";
  sheet.showModal();
  scanLog("ketuk scan langsung");
  clearTimeout(scanHint);
  scanHint = setTimeout(() => {
    scanLog(`5 detik: gambar=${hasPicture(video)} ${video.videoWidth}x${video.videoHeight}`);
    el("scanText").textContent = hasPicture(video)
      ? "Belum terbaca. Dekatkan sampai QR Code memenuhi kotak, atau ketuk Foto QR Code."
      : "Gambar kamera tidak muncul. Ketuk Foto QR Code.";
  }, 5000);
  try {
    await loadScanner();
    const stream = await navigator.mediaDevices.getUserMedia({
      video: { facingMode: "environment", width: { ideal: 1920 }, height: { ideal: 1080 } },
    });
    if (!sheet.open || scanStream) {
      stream.getTracks().forEach((t) => t.stop());
      return;
    }
    scanStream = stream;
    video.srcObject = stream;
    video.play().catch(() => {}); // autoplay saja tidak cukup di sebagian iPhone
    for (let turn = 0; scanStream === stream; turn++) {
      const size = turn % 2 ? 800 : 560;
      const text = video.videoWidth ? readQR(video, video.videoWidth, video.videoHeight, size, true) : "";
      const token = tokenFromQR(text);
      if (token) {
        sheet.close();
        useScannedToken(token);
        return;
      }
      if (text) el("scanText").textContent = "Itu bukan QR Code dari menu Pasangkan HP.";
      await new Promise((r) => setTimeout(r, 120));
    }
  } catch (err) {
    scanLog(`kamera gagal ${err.name}: ${err.message}`);
    if (!sheet.open) return;
    scanFailed(
      err.name === "NotAllowedError"
        ? "Izin kamera ditolak. Izinkan kamera di setelan browser, atau foto QR Code-nya."
        : "Kamera tidak bisa dibuka di sini. Foto QR Code-nya saja."
    );
  }
}

function stopCamera() {
  clearTimeout(scanHint);
  scanStream?.getTracks().forEach((t) => t.stop());
  scanStream = null;
  el("scanVideo").srcObject = null;
}

el("scanSheet").addEventListener("close", stopCamera);

document.addEventListener("visibilitychange", () => {
  if (document.hidden && scanStream) el("scanSheet").close();
});

// Kamera langsung hanya ada di HTTPS, dan di PWA iPhone sering hitam atau tidak merespons.
// Di kedua keadaan itu, ketukan langsung mengenai input file, yang membuka kamera bawaan HP.
const liveCamera = Boolean(navigator.mediaDevices?.getUserMedia) && navigator.standalone !== true;
el("scanPhoto").classList.toggle("hidden", liveCamera);
el("btnScan").inert = !liveCamera;
el("btnScan").addEventListener("click", scanLive);

async function openPhoto(file) {
  try {
    return await createImageBitmap(file);
  } catch (_) {
    const img = new Image();
    img.src = URL.createObjectURL(file);
    await img.decode();
    return img;
  }
}

async function readPhoto(ev) {
  const file = ev.target.files[0];
  ev.target.value = "";
  scanLog(file ? `foto ${file.type} ${Math.round(file.size / 1024)} KB` : "foto batal");
  if (!file) return;
  el("scanSheet").close();
  el("lockedTitle").textContent = "Membaca QR Code";
  el("lockedText").textContent = "Tunggu sebentar.";
  await new Promise((r) => setTimeout(r, 50)); // beri waktu layar berganti
  let text = "";
  try {
    await loadScanner();
    const img = await openPhoto(file);
    const w = img.naturalWidth || img.width;
    const h = img.naturalHeight || img.height;
    for (const [size, crop] of [[1000, false], [1000, true], [700, false], [1800, false], [600, true], [1500, true]]) {
      text = readQR(img, w, h, size, crop);
      if (text) break;
    }
    scanLog(`foto ${w}x${h} ${text ? "terbaca" : "tidak terbaca"}`);
  } catch (err) {
    scanLog(`foto gagal ${err.name}: ${err.message}`);
  }
  const token = tokenFromQR(text);
  if (token) useScannedToken(token);
  else if (text) showLocked("QR Code Tidak Cocok", "Itu bukan QR Code dari menu Pasangkan HP di PC.");
  else showLocked("QR Code Tidak Terbaca", "Foto lagi dari lebih dekat, dengan seluruh QR Code terlihat jelas.");
}

el("scanPhoto").addEventListener("change", readPhoto);
el("sheetPhoto").addEventListener("change", readPhoto);
el("scanPhoto").addEventListener("click", () => scanLog("ketuk foto"));
// Kamera langsung dilepas dulu, supaya aplikasi kamera HP bisa memakainya.
el("sheetPhoto").addEventListener("click", () => {
  scanLog("ketuk foto di lembar");
  stopCamera();
});

function showPairError(msg) {
  el("pairError").textContent = msg;
  el("pairError").classList.remove("hidden");
}

pairCard.addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const name = el("pairName").value.trim();
  if (!name) {
    showPairError("Isi nama HP dulu.");
    el("pairName").focus();
    return;
  }
  const button = el("btnPair");
  el("pairError").classList.add("hidden");
  button.disabled = true;
  try {
    const res = await fetch("/api/pair", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        qr_token: qrToken,
        master_password: el("pairPassword").value,
        device_name: name,
      }),
    });
    const data = await res.json().catch(() => ({}));
    if (res.status === 403) {
      showInvalidQR();
      return;
    }
    if (res.status === 429) {
      showLocked("Pemasangan Diblokir Sementara", `${data.error}. Setelah itu, scan ulang QR Code dari PC.`);
      return;
    }
    if (!res.ok || !data.token) throw new Error(data.error || "Gagal memasangkan HP");
    localStorage.setItem(TOKEN_KEY, data.token);
    qrToken = "";
    showToast("HP berhasil dipasangkan");
    connectWS();
  } catch (err) {
    showPairError(err instanceof TypeError ? "PC tidak terjangkau. Coba lagi." : err.message);
  } finally {
    el("pairPassword").value = "";
    button.disabled = false;
  }
});

// ---- Tampilan keadaan PC ----

function formatTime(sec) {
  const pad = (n) => String(n).padStart(2, "0");
  const h = Math.floor(sec / 3600);
  const rest = `${pad(Math.floor((sec % 3600) / 60))}:${pad(sec % 60)}`;
  return h ? `${h}:${rest}` : rest;
}

function render(st) {
  state = st;
  const t = st.timer;
  const idle = t.state === "IDLE";
  el("timerIdle").classList.toggle("hidden", !idle);
  el("timerActive").classList.toggle("hidden", idle);
  if (!idle) {
    const paused = t.state === "PAUSED";
    const text = formatTime(t.remaining_seconds);
    el("countdownText").textContent = text;
    el("countdownText").classList.toggle("long", text.length > 5);
    el("dialState").textContent = paused ? "Dijeda" : "Sisa waktu";
    const end = new Date(Date.now() + t.remaining_seconds * 1000);
    el("dialEnd").textContent = paused
      ? `dari ${Math.round(t.total_seconds / 60)} menit`
      : `Selesai ${end.toLocaleTimeString("id-ID", { hour: "2-digit", minute: "2-digit" })}`;
    el("timerActive").classList.toggle("low", !paused && t.remaining_seconds <= LOW_SECONDS);
    el("timerBar").style.transform = `scaleX(${Math.min(1, t.remaining_seconds / Math.max(t.total_seconds, 1))})`;
    el("btnTimerPause").textContent = paused ? "Lanjutkan" : "Jeda";
  }

  const a = st.audio;
  // Jangan menarik slider dari jari pengguna.
  if (!volDebounce && !volDrag) showVolume(a.volume);
  el("btnMute").setAttribute("aria-pressed", String(a.muted));
  el("volIcon").setAttribute("href", a.muted ? "#i-mute" : "#i-vol");

  const locked = Boolean(st.overlay_locked);
  el("btnLockOverlay").setAttribute("aria-pressed", String(locked));
  el("overlayTitle").textContent = locked ? "Buka kunci layar" : "Kunci layar";

  if (!el("searchResults").childElementCount) renderSearchHint();
}

function showVolume(level) {
  el("volSlider").value = level;
  el("volTile").style.setProperty("--v", level / 100);
  el("volTile").classList.toggle("high", level >= 88);
  el("volTile").classList.toggle("low", level <= 14);
  el("volLabel").textContent = level;
}

// ---- Waktu ----

const minutesInput = el("customMinutes");

function showMinutes(m) {
  minutesInput.value = Math.min(240, Math.max(1, m));
  markPreset();
}

function markPreset() {
  document.querySelectorAll("#presets button").forEach((b) => {
    b.setAttribute("aria-pressed", String(b.dataset.min === minutesInput.value));
  });
}

// Melompat ke kelipatan 5 terdekat: 43 menjadi 45 atau 40.
el("btnPlus").addEventListener("click", () => showMinutes((Math.floor((+minutesInput.value || 0) / 5) + 1) * 5));
el("btnMinus").addEventListener("click", () => showMinutes((Math.ceil((+minutesInput.value || 0) / 5) - 1) * 5));
el("presets").addEventListener("click", (ev) => {
  if (ev.target.dataset.min) showMinutes(+ev.target.dataset.min);
});
minutesInput.addEventListener("input", markPreset);
minutesInput.addEventListener("focus", () => minutesInput.select());

el("btnTimerStart").addEventListener("click", () => {
  const minutes = Number(minutesInput.value);
  if (!Number.isInteger(minutes) || minutes < 1 || minutes > 240) {
    showToast("Isi durasi 1 sampai 240 menit");
    return;
  }
  command("/api/timer/start", { minutes });
});
el("btnTimerAdd").addEventListener("click", () => command("/api/timer/add", { minutes: 10 }));
el("btnTimerPause").addEventListener("click", () =>
  command(state.timer.state === "PAUSED" ? "/api/timer/resume" : "/api/timer/pause")
);
el("btnTimerStop").addEventListener("click", () => command("/api/timer/stop"));

el("volSlider").addEventListener("input", (ev) => {
  const level = Number(ev.target.value);
  showVolume(level);
  clearTimeout(volDebounce);
  volDebounce = setTimeout(async () => {
    try {
      await api("/api/volume", "POST", { volume: level });
    } catch (err) {
      showToast(err.message);
    }
    volDebounce = null;
  }, 80);
});

// Geser naik atau turun di mana saja pada panel. Ketukan saja tidak mengubah volume.
const volTile = el("volTile");
volTile.addEventListener("pointerdown", (ev) => {
  if (el("volSlider").disabled) return;
  volDrag = { y: ev.clientY, from: Number(el("volSlider").value) };
  volTile.setPointerCapture(ev.pointerId);
});
volTile.addEventListener("pointermove", (ev) => {
  if (!volDrag) return;
  const moved = ((volDrag.y - ev.clientY) / volTile.clientHeight) * 100;
  const level = Math.round(Math.min(100, Math.max(0, volDrag.from + moved)));
  if (level === Number(el("volSlider").value)) return;
  el("volSlider").value = level;
  el("volSlider").dispatchEvent(new Event("input"));
});
["pointerup", "pointercancel"].forEach((type) =>
  volTile.addEventListener(type, () => {
    volDrag = null;
  })
);
el("btnMute").addEventListener("click", () => command("/api/mute", { muted: !state.audio.muted }));

// ---- YouTube ----

function showResultMessage(text) {
  const p = document.createElement("p");
  p.className = "empty";
  p.textContent = text;
  el("searchResults").replaceChildren(p);
}

function renderSearchHint() {
  showResultMessage(
    state.has_youtube_api_key === false
      ? "Pencarian perlu YouTube API Key. Isi lewat menu Pengaturan di PC."
      : "Cari video, lalu ketuk untuk memutarnya di PC."
  );
}

function videoButton(v) {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = "video";
  const img = document.createElement("img");
  img.src = v.thumbnail;
  img.alt = "";
  img.loading = "lazy";
  const text = document.createElement("span");
  const title = document.createElement("b");
  title.textContent = v.title;
  const info = document.createElement("small");
  info.textContent = [v.channel, v.duration].filter(Boolean).join(", ");
  text.append(title, info);
  btn.append(img, text);
  btn.addEventListener("click", () => command("/api/youtube/play", { video_id: v.video_id }, "Memutar di PC"));
  return btn;
}

el("searchForm").addEventListener("submit", async (ev) => {
  ev.preventDefault();
  const q = el("searchInput").value.trim();
  if (!q) return;
  el("searchInput").blur();
  showResultMessage("Mencari video");
  try {
    const { items } = await api(`/api/youtube/search?q=${encodeURIComponent(q)}`, "GET");
    if (items?.length) el("searchResults").replaceChildren(...items.map(videoButton));
    else showResultMessage("Tidak ada video yang cocok. Coba kata lain.");
  } catch (err) {
    showResultMessage(err.message);
  }
});
document.querySelectorAll("[data-cmd]").forEach((btn) =>
  btn.addEventListener("click", () => command(btn.dataset.cmd, null, btn.dataset.done))
);

// ---- PC ----

el("btnLockOverlay").addEventListener("click", () =>
  command(state.overlay_locked ? "/api/lock/unlock" : "/api/lock/overlay")
);
const sleepPC = async () => {
  if (await command("/api/power/sleep")) showResting("sleep");
};
el("btnSleepTile").addEventListener("click", sleepPC);

const powerSheet = el("powerSheet");
el("btnPower").addEventListener("click", () => powerSheet.showModal());
// Setiap pilihan, tombol Tutup, dan ketukan di luar panel menutup lembar ini.
powerSheet.addEventListener("click", (ev) => {
  if (ev.target.closest("button") || ev.offsetY < 0) powerSheet.close();
});
el("btnLockWindows").addEventListener("click", () => command("/api/lock/windows", null, "Windows dikunci"));
el("btnSleep").addEventListener("click", sleepPC);

const sheet = el("shutdownSheet");
el("btnShutdown").addEventListener("click", () => {
  sheet.returnValue = "";
  sheet.showModal();
});
sheet.addEventListener("click", (ev) => {
  if (ev.target === sheet && ev.offsetY < 0) sheet.close("no");
});
sheet.addEventListener("close", async () => {
  if (sheet.returnValue === "yes" && (await command("/api/power/shutdown"))) showResting("off");
});

el("btnUpdateAgent").addEventListener("click", async () => {
  showToast("Memeriksa versi terbaru");
  const data = await command("/api/system/update");
  if (data) showToast(data.message || "Selesai");
});

// ---- Pemasangan sebagai aplikasi (hanya tersedia lewat HTTPS) ----

let installPrompt = null;
addEventListener("beforeinstallprompt", (ev) => {
  ev.preventDefault();
  installPrompt = ev;
  el("btnInstall").classList.remove("hidden");
});
addEventListener("appinstalled", () => el("btnInstall").classList.add("hidden"));
el("btnInstall").addEventListener("click", async () => {
  if (!installPrompt) return;
  installPrompt.prompt();
  await installPrompt.userChoice;
  installPrompt = null;
  el("btnInstall").classList.add("hidden");
});
if ("serviceWorker" in navigator && isSecureContext) {
  navigator.serviceWorker.register("/sw.js").catch(() => {});
}

// Saat aplikasi dibuka lagi, langsung periksa apakah akses HP ini sudah dicabut.
document.addEventListener("visibilitychange", () => {
  if (!document.hidden && getToken()) api("/api/state", "GET").catch(() => {});
});

markPreset();
setConnected(false);
checkGatewayStatus();
connectWS();
