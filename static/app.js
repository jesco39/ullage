(function () {
  "use strict";

  const cfg = window.ULLAGE_CONFIG || { sessionId: 0, confirmedCount: 0 };
  const skus = Array.isArray(window.ULLAGE_SKUS) ? window.ULLAGE_SKUS : [];

  const sessionSelect = document.getElementById("session-select");
  const confirmedBadge = document.getElementById("session-confirmed-count");
  const toggleNewSession = document.getElementById("toggle-new-session");
  const newSessionForm = document.getElementById("new-session-form");
  const cancelNewSession = document.getElementById("cancel-new-session");

  const modeBtns = document.querySelectorAll(".mode-btn");
  const modeHint = document.getElementById("mode-hint");
  const cameraBtnLabel = document.getElementById("camera-btn-label");
  const cameraInput = document.getElementById("camera-input");
  const libraryInput = document.getElementById("library-input");

  const retakeBanner = document.getElementById("retake-banner");
  const cancelRetakeBtn = document.getElementById("cancel-retake");

  const loadingCard = document.getElementById("loading-card");
  const loadingTitle = document.getElementById("loading-title");
  const loadingElapsed = document.getElementById("loading-elapsed");
  const scanError = document.getElementById("scan-error");
  const scanToast = document.getElementById("scan-toast");
  const reviewArea = document.getElementById("review-area");

  let activeMode = "single";
  let retakeReplaceId = 0;
  let retakeReturnShelfEl = null;
  let retakeShelfItemEl = null;
  let timerHandle = null;

  function showError(msg) {
    scanError.textContent = msg;
    scanError.hidden = false;
  }

  function clearMessages() {
    scanError.hidden = true;
    scanToast.hidden = true;
  }

  function showToast(msg) {
    scanToast.textContent = msg;
    scanToast.hidden = false;
    setTimeout(() => {
      if (scanToast.textContent === msg) scanToast.hidden = true;
    }, 4500);
  }

  function setMode(mode) {
    activeMode = mode === "shelf" ? "shelf" : "single";
    modeBtns.forEach((btn) => {
      const isActive = btn.dataset.mode === activeMode;
      btn.classList.toggle("active", isActive);
      btn.setAttribute("aria-selected", isActive ? "true" : "false");
    });
    if (activeMode === "shelf") {
      modeHint.innerHTML =
        "Capture bottles straight-on in a single row. Occluded, clear, or opaque bottles will be flagged for a quick <strong>Retake Single</strong> fallback.";
      cameraBtnLabel.textContent = "Take Shelf Photo";
    } else {
      modeHint.innerHTML =
        "Hold the bottle at <strong>eye level</strong> so the liquid line isn't distorted by angle. Clear lighting behind clear spirits helps.";
      cameraBtnLabel.textContent = "Take Bottle Photo";
    }
  }

  function setRetake(replaceId, shelfItemEl) {
    retakeReplaceId = replaceId;
    retakeShelfItemEl = shelfItemEl || null;
    if (replaceId > 0) {
      setMode("single");
      retakeBanner.hidden = false;
      cameraBtnLabel.textContent = "Retake Single Bottle";
      document.getElementById("capture-card").scrollIntoView({ behavior: "smooth", block: "start" });
    } else {
      retakeBanner.hidden = true;
      retakeShelfItemEl = null;
      setMode(activeMode);
    }
  }

  if (sessionSelect) {
    sessionSelect.addEventListener("change", () => {
      window.location.href = "/?session=" + encodeURIComponent(sessionSelect.value);
    });
  }

  if (toggleNewSession) {
    toggleNewSession.addEventListener("click", () => {
      newSessionForm.hidden = !newSessionForm.hidden;
    });
  }
  if (cancelNewSession) {
    cancelNewSession.addEventListener("click", () => {
      newSessionForm.hidden = true;
    });
  }
  if (cancelRetakeBtn) {
    cancelRetakeBtn.addEventListener("click", () => setRetake(0, null));
  }

  modeBtns.forEach((btn) => {
    btn.addEventListener("click", () => {
      if (retakeReplaceId > 0 && btn.dataset.mode === "shelf") {
        setRetake(0, null);
      }
      setMode(btn.dataset.mode);
    });
  });

  function startLoading(mode) {
    clearMessages();
    loadingTitle.textContent = mode === "shelf" ? "Scanning shelf bottles…" : "Analyzing bottle…";
    const start = Date.now();
    loadingElapsed.textContent = "0.0s";
    loadingCard.hidden = false;
    clearInterval(timerHandle);
    timerHandle = setInterval(() => {
      const sec = ((Date.now() - start) / 1000).toFixed(1);
      loadingElapsed.textContent = sec + "s";
    }, 100);
  }

  function stopLoading() {
    clearInterval(timerHandle);
    loadingCard.hidden = true;
  }

  function snapTenth(v) {
    const num = Number(v);
    if (!Number.isFinite(num)) return 0;
    return Math.min(1, Math.max(0, Math.round(num * 10) / 10));
  }

  function fmtTenth(v) {
    return snapTenth(v).toFixed(1);
  }

  // Downscale large phone photos client-side for faster uploads over Wi-Fi.
  function resizeImageIfNeeded(file, maxDim) {
    return new Promise((resolve) => {
      if (!file || !file.type || !file.type.startsWith("image/") || file.type === "image/heic" || file.type === "image/heif") {
        resolve(file);
        return;
      }
      const img = new Image();
      const url = URL.createObjectURL(file);
      img.onload = () => {
        URL.revokeObjectURL(url);
        const w = img.naturalWidth || img.width;
        const h = img.naturalHeight || img.height;
        if (!w || !h || (w <= maxDim && h <= maxDim && file.size <= 1.5 * 1024 * 1024)) {
          resolve(file);
          return;
        }
        const scale = Math.min(1, maxDim / Math.max(w, h));
        const canvas = document.createElement("canvas");
        canvas.width = Math.round(w * scale);
        canvas.height = Math.round(h * scale);
        const ctx = canvas.getContext("2d");
        if (!ctx) {
          resolve(file);
          return;
        }
        ctx.drawImage(img, 0, 0, canvas.width, canvas.height);
        canvas.toBlob(
          (blob) => {
            if (!blob) {
              resolve(file);
              return;
            }
            resolve(new File([blob], "scan.jpg", { type: "image/jpeg" }));
          },
          "image/jpeg",
          0.85
        );
      };
      img.onerror = () => {
        URL.revokeObjectURL(url);
        resolve(file);
      };
      img.src = url;
    });
  }

  async function handleFileSelected(file) {
    if (!file) return;
    const mode = retakeReplaceId > 0 ? "single" : activeMode;
    const replaceId = retakeReplaceId;
    startLoading(mode);

    try {
      const prepared = await resizeImageIfNeeded(file, 1600);
      const fd = new FormData();
      fd.append("photo", prepared);
      fd.append("session_id", String(cfg.sessionId));
      fd.append("mode", mode);
      if (replaceId > 0) {
        fd.append("replace_count_id", String(replaceId));
      }

      const resp = await fetch("/api/scan", { method: "POST", body: fd });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) {
        throw new Error(data.error || "Scan failed (HTTP " + resp.status + ")");
      }

      stopLoading();
      renderScanResult(data);
    } catch (err) {
      stopLoading();
      showError(err.message || "Could not scan photo.");
    } finally {
      cameraInput.value = "";
      libraryInput.value = "";
    }
  }

  cameraInput.addEventListener("change", () => {
    if (cameraInput.files && cameraInput.files[0]) {
      handleFileSelected(cameraInput.files[0]);
    }
  });
  libraryInput.addEventListener("change", () => {
    if (libraryInput.files && libraryInput.files[0]) {
      handleFileSelected(libraryInput.files[0]);
    }
  });

  function el(tag, attrs, children) {
    const node = document.createElement(tag);
    if (attrs) {
      Object.entries(attrs).forEach(([k, v]) => {
        if (k === "class") node.className = v;
        else if (k === "text") node.textContent = v;
        else if (k.startsWith("on") && typeof v === "function") node.addEventListener(k.slice(2), v);
        else if (v !== null && v !== undefined && v !== false) node.setAttribute(k, v === true ? "" : String(v));
      });
    }
    if (Array.isArray(children)) {
      children.forEach((c) => {
        if (c) node.appendChild(typeof c === "string" ? document.createTextNode(c) : c);
      });
    }
    return node;
  }

  function confidenceBadge(conf) {
    if (conf === "high") return el("span", { class: "badge badge-ok", text: "high conf" });
    if (conf === "low") return el("span", { class: "badge badge-warn", text: "low conf" });
    return el("span", { class: "badge", text: "med conf" });
  }

  function buildSKUSelect(selectedId) {
    const sel = el("select", { class: "select sku-select" });
    sel.appendChild(el("option", { value: "", text: "— Unmatched / Pick SKU —" }));
    skus.forEach((s) => {
      const opt = el("option", {
        value: String(s.id),
        text: s.name + " (" + s.size_ml + "ml · " + s.sku_code + ")",
      });
      if (selectedId && Number(selectedId) === Number(s.id)) {
        opt.selected = true;
      }
      sel.appendChild(opt);
    });
    return sel;
  }

  function buildQuickAddBox(count) {
    const nameInput = el("input", { class: "input", type: "text", placeholder: "Bottle name", value: count.detected_name || "" });
    const brandInput = el("input", { class: "input", type: "text", placeholder: "Brand", value: count.brand || "" });
    const catInput = el("input", { class: "input", type: "text", placeholder: "Category", value: count.category || "" });
    const sizeInput = el("input", { class: "input", type: "number", placeholder: "ml", value: String(count.size_ml || 750) });
    const opaqueCheck = el("input", { type: "checkbox" });
    opaqueCheck.checked = !!count.is_opaque;

    const box = el("div", { class: "quick-add-box", hidden: true }, [
      el("div", { class: "field-label", text: "Add unmatched bottle to catalog on confirm" }),
      nameInput,
      el("div", { class: "form-row" }, [brandInput, catInput]),
      el("div", { class: "form-row" }, [
        sizeInput,
        el("label", { class: "checkbox-label" }, [opaqueCheck, el("span", { text: "Opaque bottle" })]),
      ]),
    ]);

    return { box, nameInput, brandInput, catInput, sizeInput, opaqueCheck };
  }

  function pushCreatedSKU(created) {
    if (!created || !created.id) return;
    if (!skus.some((s) => Number(s.id) === Number(created.id))) {
      skus.push(created);
    }
  }

  async function confirmSingleOrShelfItem(count, skuSelect, quickAdd, finalValue) {
    const body = {
      final_value: snapTenth(finalValue),
      replace_count_id: count.replace_count_id || 0,
    };
    if (!quickAdd.box.hidden && quickAdd.nameInput.value.trim() !== "") {
      body.create_sku = true;
      body.name = quickAdd.nameInput.value.trim();
      body.brand = quickAdd.brandInput.value.trim();
      body.category = quickAdd.catInput.value.trim();
      body.size_ml = parseInt(quickAdd.sizeInput.value, 10) || 750;
      body.is_opaque = quickAdd.opaqueCheck.checked;
    } else if (skuSelect.value) {
      body.sku_id = parseInt(skuSelect.value, 10);
    }

    const resp = await fetch("/api/counts/" + count.id + "/confirm", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
    const data = await resp.json().catch(() => ({}));
    if (!resp.ok) {
      throw new Error(data.error || "Could not confirm count");
    }
    if (data.created_sku) {
      pushCreatedSKU(data.created_sku);
    }
    if (typeof data.session_confirmed_count === "number" && confirmedBadge) {
      confirmedBadge.textContent = String(data.session_confirmed_count);
    }
    return data;
  }

  function renderScanResult(data) {
    reviewArea.hidden = false;

    if (data.mode === "shelf") {
      renderShelfReview(data);
      return;
    }

    const count = (data.counts && data.counts[0]) || null;
    if (!count) {
      showError("No bottle detected in photo. Try retaking closer and at eye level.");
      return;
    }

    const currentRetakeShelf = retakeShelfItemEl;
    const savedShelfContainer = retakeReturnShelfEl;

    const card = el("div", { class: "card" });

    const readout = el("div", { class: "gauge-readout", text: fmtTenth(count.final_value) });
    const fillBar = el("div", { class: "gauge-fill" });
    fillBar.style.height = snapTenth(count.final_value) * 100 + "%";

    const slider = el("input", {
      type: "range",
      min: "0",
      max: "1",
      step: "0.1",
      value: fmtTenth(count.final_value),
      class: "vertical-slider",
      "aria-label": "Remaining bottle volume in tenths",
    });

    function updateVal(v) {
      const snapped = snapTenth(v);
      slider.value = fmtTenth(snapped);
      readout.textContent = fmtTenth(snapped);
      fillBar.style.height = snapped * 100 + "%";
    }

    slider.addEventListener("input", () => updateVal(slider.value));

    const minusBtn = el("button", { type: "button", class: "step-btn", text: "−", onclick: () => updateVal(Number(slider.value) - 0.1) });
    const plusBtn = el("button", { type: "button", class: "step-btn", text: "+", onclick: () => updateVal(Number(slider.value) + 0.1) });

    const grid = el("div", { class: "single-review-grid" }, [
      el("div", { class: "photo-stage" }, [el("img", { src: data.photo_url, alt: "Captured bottle" })]),
      el("div", { class: "gauge-panel" }, [
        readout,
        el("div", { class: "gauge-ai-tag", text: "AI: " + fmtTenth(count.ai_estimate) }),
        el("div", { class: "gauge-track-wrap" }, [
          el("div", { class: "gauge-bar" }, [fillBar]),
          slider,
        ]),
        el("div", { class: "step-row" }, [minusBtn, plusBtn]),
      ]),
    ]);

    const badges = el("div", { class: "meta-badges" }, [
      el("span", { class: "badge", text: (data.latency_ms / 1000).toFixed(1) + "s" }),
      confidenceBadge(count.confidence),
      count.matched_sku_id
        ? el("span", { class: "badge badge-ok", text: "Catalog Match" })
        : el("span", { class: "badge badge-warn", text: "Unmatched" }),
      count.is_opaque ? el("span", { class: "badge badge-warn", text: "Opaque — Set Manually" }) : null,
    ]);

    const skuSelect = buildSKUSelect(count.matched_sku_id);
    const quickAdd = buildQuickAddBox(count);
    const toggleQuickAddBtn = el("button", {
      type: "button",
      class: "btn btn-ghost btn-xs",
      text: count.matched_sku_id ? "+ Add as new SKU instead" : "+ Add bottle to catalog",
      onclick: () => {
        quickAdd.box.hidden = !quickAdd.box.hidden;
      },
    });
    if (!count.matched_sku_id) {
      quickAdd.box.hidden = false;
    }

    const confirmBtn = el("button", {
      type: "button",
      class: "btn btn-primary btn-lg",
      text: count.replace_count_id > 0 ? "Confirm Replacement" : "Confirm & Next Bottle",
      onclick: async () => {
        confirmBtn.disabled = true;
        try {
          const res = await confirmSingleOrShelfItem(count, skuSelect, quickAdd, slider.value);
          showToast(
            "Saved " +
              fmtTenth(res.final_value) +
              (res.was_overridden ? " (overridden from " + fmtTenth(count.ai_estimate) + ")" : " (matched AI)")
          );

          if (count.replace_count_id > 0 && savedShelfContainer) {
            if (currentRetakeShelf) {
              currentRetakeShelf.classList.add("done");
              currentRetakeShelf.classList.remove("flagged");
              const statusNote = currentRetakeShelf.querySelector(".shelf-status-note");
              if (statusNote) statusNote.textContent = "Replaced with single shot (" + fmtTenth(res.final_value) + ")";
              currentRetakeShelf.querySelectorAll("button, input, select").forEach((n) => (n.disabled = true));
            }
            setRetake(0, null);
            reviewArea.innerHTML = "";
            reviewArea.appendChild(savedShelfContainer);
            retakeReturnShelfEl = null;
          } else {
            setRetake(0, null);
            reviewArea.innerHTML = "";
            reviewArea.hidden = true;
            window.scrollTo({ top: 0, behavior: "smooth" });
          }
        } catch (err) {
          confirmBtn.disabled = false;
          showError(err.message || "Failed to save count.");
        }
      },
    });

    const discardBtn = el("button", {
      type: "button",
      class: "btn btn-ghost",
      text: "Discard",
      onclick: async () => {
        await fetch("/api/counts/" + count.id + "/discard", { method: "POST" }).catch(() => {});
        if (count.replace_count_id > 0 && savedShelfContainer) {
          setRetake(0, null);
          reviewArea.innerHTML = "";
          reviewArea.appendChild(savedShelfContainer);
          retakeReturnShelfEl = null;
        } else {
          reviewArea.innerHTML = "";
          reviewArea.hidden = true;
        }
      },
    });

    card.appendChild(
      el("div", { class: "shelf-header" }, [
        el("h2", { text: count.sku_name || count.detected_name || "Bottle Estimate" }),
        badges,
      ])
    );
    card.appendChild(grid);
    if (count.visual_cue) {
      card.appendChild(el("p", { class: "cue-box", text: "AI cue: " + count.visual_cue }));
    }
    card.appendChild(
      el("div", { class: "sku-block" }, [
        el("label", { class: "field-label", text: "SKU" }),
        skuSelect,
        el("div", {}, [toggleQuickAddBtn]),
        quickAdd.box,
      ])
    );
    card.appendChild(el("div", { class: "btn-group" }, [confirmBtn, discardBtn]));

    reviewArea.innerHTML = "";
    reviewArea.appendChild(card);
    card.scrollIntoView({ behavior: "smooth", block: "start" });
  }

  function renderShelfReview(data) {
    const counts = data.counts || [];
    const flaggedCount = counts.filter((c) => c.needs_followup || c.is_opaque || c.confidence === "low").length;

    const container = el("div", { class: "card" });
    const list = el("div", { class: "shelf-list" });
    const pendingItems = [];

    const confirmAllBtn = el("button", {
      type: "button",
      class: "btn btn-primary btn-sm",
      text: "Confirm All Remaining",
      onclick: async () => {
        confirmAllBtn.disabled = true;
        let saved = 0;
        for (const item of pendingItems) {
          if (item.el.classList.contains("done")) continue;
          try {
            await item.confirm();
            saved++;
          } catch (err) {
            showError(err.message || "Error confirming shelf bottle.");
            break;
          }
        }
        confirmAllBtn.disabled = false;
        if (saved > 0) showToast("Confirmed " + saved + " shelf bottle" + (saved === 1 ? "" : "s") + ".");
      },
    });

    container.appendChild(
      el("div", { class: "shelf-header" }, [
        el("div", {}, [
          el("h2", { text: "Shelf Scan: " + counts.length + " bottle" + (counts.length === 1 ? "" : "s") + " detected" }),
          el("p", {
            class: "muted small",
            text:
              (data.latency_ms / 1000).toFixed(1) +
              "s · " +
              flaggedCount +
              " flagged for retake or closer check",
          }),
        ]),
        counts.length ? confirmAllBtn : null,
      ])
    );

    container.appendChild(el("img", { src: data.photo_url, alt: "Shelf scan", class: "shelf-photo" }));

    if (!counts.length) {
      container.appendChild(el("p", { class: "muted", text: "No bottles detected. Try capturing closer or switching to Single Bottle mode." }));
      reviewArea.innerHTML = "";
      reviewArea.appendChild(container);
      return;
    }

    counts.forEach((count, idx) => {
      const flagged = count.needs_followup || count.is_opaque || count.confidence === "low";
      const itemEl = el("div", { class: "shelf-item" + (flagged ? " flagged" : "") });

      const statusNote = el("div", { class: "muted small shelf-status-note", text: count.visual_cue || "" });
      const skuSelect = buildSKUSelect(count.matched_sku_id);
      const quickAdd = buildQuickAddBox(count);

      const readout = el("div", { class: "shelf-readout", text: fmtTenth(count.final_value) });
      const slider = el("input", {
        type: "range",
        min: "0",
        max: "1",
        step: "0.1",
        value: fmtTenth(count.final_value),
        class: "horiz-slider",
        "aria-label": "Fill level for bottle " + (idx + 1),
      });

      function setSlider(v) {
        const snapped = snapTenth(v);
        slider.value = fmtTenth(snapped);
        readout.textContent = fmtTenth(snapped);
      }
      slider.addEventListener("input", () => setSlider(slider.value));

      const confirmItem = async () => {
        const res = await confirmSingleOrShelfItem(count, skuSelect, quickAdd, slider.value);
        itemEl.classList.add("done");
        itemEl.classList.remove("flagged");
        statusNote.textContent = "Confirmed: " + fmtTenth(res.final_value) + (res.was_overridden ? " (edited)" : "");
        itemEl.querySelectorAll("button, input, select").forEach((n) => (n.disabled = true));
      };

      const confirmBtn = el("button", {
        type: "button",
        class: "btn btn-primary btn-sm",
        text: "Confirm",
        onclick: async () => {
          confirmBtn.disabled = true;
          try {
            await confirmItem();
          } catch (err) {
            confirmBtn.disabled = false;
            showError(err.message || "Could not confirm bottle.");
          }
        },
      });

      const retakeBtn = el("button", {
        type: "button",
        class: "btn btn-secondary btn-sm",
        text: "Retake Single",
        onclick: () => {
          retakeReturnShelfEl = container;
          setRetake(count.id, itemEl);
        },
      });

      const discardBtn = el("button", {
        type: "button",
        class: "btn btn-ghost btn-sm",
        text: "Discard",
        onclick: async () => {
          await fetch("/api/counts/" + count.id + "/discard", { method: "POST" }).catch(() => {});
          itemEl.classList.add("done");
          itemEl.classList.remove("flagged");
          statusNote.textContent = "Discarded";
          itemEl.querySelectorAll("button, input, select").forEach((n) => (n.disabled = true));
        },
      });

      itemEl.appendChild(
        el("div", { class: "shelf-item-head" }, [
          el("strong", { text: "#" + (count.position_index || idx + 1) + " · " + (count.sku_name || count.detected_name || "Unknown Bottle") }),
          el("div", { class: "meta-badges" }, [
            confidenceBadge(count.confidence),
            el("span", { class: "badge", text: "AI " + fmtTenth(count.ai_estimate) }),
            count.is_opaque ? el("span", { class: "badge badge-warn", text: "opaque" }) : null,
            count.needs_followup ? el("span", { class: "badge badge-warn", text: "retake suggested" }) : null,
          ]),
        ])
      );
      itemEl.appendChild(skuSelect);
      itemEl.appendChild(
        el("div", { class: "horiz-slider-row" }, [
          el("button", { type: "button", class: "step-btn", text: "−", onclick: () => setSlider(Number(slider.value) - 0.1) }),
          slider,
          el("button", { type: "button", class: "step-btn", text: "+", onclick: () => setSlider(Number(slider.value) + 0.1) }),
          readout,
        ])
      );
      itemEl.appendChild(statusNote);
      itemEl.appendChild(el("div", { class: "shelf-item-actions" }, [confirmBtn, retakeBtn, discardBtn]));

      list.appendChild(itemEl);
      pendingItems.push({ el: itemEl, confirm: confirmItem });
    });

    container.appendChild(list);
    reviewArea.innerHTML = "";
    reviewArea.appendChild(container);
    container.scrollIntoView({ behavior: "smooth", block: "start" });
  }
})();
