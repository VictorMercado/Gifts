// Live speech-to-text for the voice input sheet, using the browser's
// built-in speech recognition (Safari, Chrome, Edge). Audio never reaches the
// server. Browsers without it keep the plain textarea + keyboard dictation.
(() => {
  const SR = window.SpeechRecognition || window.webkitSpeechRecognition;
  const mic = document.querySelector("[data-voice-mic]");
  const text = document.querySelector("[data-voice-text]");
  if (!SR || !mic || !text || !window.isSecureContext) return;

  const label = mic.querySelector("[data-voice-label]");
  mic.hidden = false;
  document.querySelector("[data-voice-fallback]").hidden = true;

  let rec = null, listening = false, base = "";

  const setState = (on) => {
    listening = on;
    mic.classList.toggle("is-on", on);
    label.textContent = on ? "Recording… tap to stop" : "Tap to start recording";
  };

  const start = () => {
    rec = new SR();
    rec.lang = navigator.language || "en-US";
    rec.continuous = true;
    rec.interimResults = true;
    base = text.value.trim() ? text.value.trim() + " " : "";
    rec.onresult = (e) => {
      let heard = "";
      for (const r of e.results) heard += r[0].transcript;
      text.value = base + heard;
    };
    // Some browsers (iOS) end the session after a pause; keep going until stopped.
    rec.onend = () => {
      if (listening) { base = text.value.trim() + " "; try { rec.start(); } catch { setState(false); } }
    };
    rec.onerror = (e) => {
      if (e.error === "not-allowed" || e.error === "service-not-allowed") {
        label.textContent = "Microphone access denied. Grant permission in settings, or use the keyboard 🎤";
        listening = false;
        mic.classList.remove("is-on");
      }
    };
    setState(true);
    rec.start();
  };

  const stop = () => { setState(false); rec && rec.stop(); };

  mic.addEventListener("click", () => (listening ? stop() : start()));
  // Stop listening when the sheet closes or the form is sent.
  window.addEventListener("hashchange", () => { if (listening && location.hash !== "#voice") stop(); });
  text.form.addEventListener("submit", () => listening && stop());
  document.body.addEventListener("htmx:beforeRequest", () => listening && stop());
})();
