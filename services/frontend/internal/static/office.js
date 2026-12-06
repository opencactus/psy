const formatOfficeDate = (value) => {
  if (!value) return "—";
  const date = new Date(value);
  return Number.isNaN(date.getTime())
    ? String(value)
    : date.toLocaleDateString("ru-RU");
};

(() => {
  const root = document.querySelector("[data-owner-dashboard]");
  if (!root) return;
  const csrf = root.dataset.csrf;
  const subtab = root.dataset.activeSubtab || "";
  const isOwner = root.dataset.role === "owner";
  const modal = document.querySelector("[data-office-modal]");
  const modalTitle = modal && modal.querySelector("[data-modal-title]");
  const modalBody = modal && modal.querySelector("[data-modal-body]");
  let lastFocus = null;
  let restorePickerState = null;
  let cleanupServiceForm;
  let cancelModalClose;
  const esc = (value) =>
    String(value ?? "").replace(
      /[&<>"']/g,
      (char) =>
        ({
          "&": "&amp;",
          "<": "&lt;",
          ">": "&gt;",
          '"': "&quot;",
          "'": "&#39;",
        })[char],
    );
  const json = async (url, options) => {
    const response = await fetch(url, options);
    if (response.status === 204) return null;
    const text = await response.text();
    let payload = null;
    try {
      payload = text ? JSON.parse(text) : null;
    } catch (_) {
      payload = null;
    }
    if (!response.ok) {
      const message =
        (payload && (payload.message || payload.error)) ||
        text ||
        "HTTP " + response.status;
      throw new Error(message);
    }
    return payload;
  };
  const showModal = (title, body, keepServiceForm = false) => {
    if (!modal) return;
    cancelModalClose?.();
    if (restorePickerState) restorePickerState();
    if (!keepServiceForm) {
      cleanupServiceForm?.();
      cleanupServiceForm = undefined;
    }
    if (!keepServiceForm || !modal.open) lastFocus = document.activeElement;
    modalTitle.textContent = title;
    modalBody.innerHTML = body;
    decorateActionButtons(modalBody);
    modal.classList.remove("is-closing");
    if (!modal.open) modal.showModal();
    const focusable = modal.querySelector("button,input,textarea,select");
    if (focusable) focusable.focus();
  };
  const closeModal = () => {
    if (!modal || !modal.open || modal.classList.contains("is-closing")) return;
    cleanupServiceForm?.();
    cleanupServiceForm = undefined;
    modal.classList.add("is-closing");
    const finish = () => {
      clearClose();
      modal.classList.remove("is-closing");
      if (modal.open) modal.close();
      if (lastFocus) lastFocus.focus();
    };
    const onAnimationEnd = (event) => {
      if (event.target === modal && event.animationName === "office-modal-out") finish();
    };
    const timer = setTimeout(finish, 250);
    const clearClose = () => {
      clearTimeout(timer);
      modal.removeEventListener("animationend", onAnimationEnd);
      cancelModalClose = undefined;
    };
    cancelModalClose = clearClose;
    modal.addEventListener("animationend", onAnimationEnd);
  };
  const iconPaths = {
    edit: '<path d="M4 20h4l11-11-4-4L4 16v4Zm9-13 4 4"/>',
    delete: '<path d="M4 7h16M9 7V4h6v3m3 0-1 13H7L6 7m4 4v5m4-5v5"/>',
    archive: '<rect x="4" y="4" width="16" height="4" rx="1"/><path d="M6 8v12h12V8m-8 4h4"/>',
    restore: '<path d="M5 10a7 7 0 1 1 2 7m-2-7V5m0 5h5"/>',
    external: '<path d="M14 4h6v6m0-6L10 14m0-9H5v14h14v-5"/>',
    check: '<path d="m5 12 4 4L19 6" stroke-width="2.4"/>',
    grip: '<path d="M9 5h.01M15 5h.01M9 12h.01M15 12h.01M9 19h.01M15 19h.01" stroke-width="2.5"/>',
  };
  const tableIcon = (icon) =>
    '<svg class="office-table-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">' +
    iconPaths[icon] + "</svg>";
  const actionButtons = [
    ["office-edit-flow", "Редактировать поток", "edit"],
    ["office-edit-group", "Редактировать группу", "edit"],
    ["office-edit-service", "Редактировать услугу", "edit"],
    ["office-edit-review", "Редактировать отзыв", "edit"],
    ["office-edit-category", "Редактировать категорию", "edit"],
    ["office-edit-class", "Редактировать класс", "edit"],
    ["office-edit-participant", "Редактировать участника", "edit"],
    ["office-delete-review", "Удалить отзыв", "delete"],
    ["office-delete-category", "Удалить категорию", "delete"],
    ["office-delete-participant", "Удалить участника", "delete"],
    ["office-edit-employee", "Редактировать методиста", "edit"],
    ["office-edit-teacher", "Редактировать преподавателя", "edit"],
    ["office-delete-teacher", "Удалить преподавателя", "delete"],
    ["office-service-archive", "В архив", "archive"],
    ["office-service-restore", "Восстановить услугу", "restore"],
  ];
  const decorateActionButtons = (container) => {
    if (!container) return;
    actionButtons.forEach(([className, label, icon]) => {
      container.querySelectorAll("." + className).forEach((button) => {
        button.classList.add("office-icon-action");
        button.setAttribute("aria-label", label);
        button.setAttribute("title", label);
        button.innerHTML = tableIcon(icon);
      });
    });
  };
  const errorMessage = (error, fallback) =>
    error && error.message && error.message !== "request failed"
      ? error.message
      : fallback;
  const showError = (title, error, fallback) =>
    showModal(title, "<p>" + esc(errorMessage(error, fallback)) + "</p>");
  if (modal) {
    modal
      .querySelector("[data-modal-close]")
      .addEventListener("click", closeModal);
    modal.addEventListener("click", async (event) => {
      const closeButton = event.target.closest("[data-modal-close]");
      if (closeButton || event.target === modal) {
        if (restorePickerState) restorePickerState();
        else closeModal();
        return;
      }
      const addGroupButton = event.target.closest("[data-add-group-flow]");
      if (addGroupButton) {
        showModal("Добавить группу", groupCreateMarkup(addGroupButton.dataset.addGroupFlow));
        bindCreateForm(modalBody.querySelector('form[data-create="group"]'));
        return;
      }
      const restoreButton = event.target.closest(".office-service-restore");
      if (restoreButton) {
        try {
          await json(
            "/api/v1/owner/services/" +
              encodeURIComponent(restoreButton.dataset.id) +
              "/restore",
            { method: "POST", headers: { "X-CSRF-Token": csrf } },
          );
          closeModal();
          loadContent();
        } catch (error) {
          showError(
            "Ошибка восстановления",
            error,
            "Не удалось восстановить услугу.",
          );
        }
        return;
      }
      const groupRow = event.target.closest("tr[data-modal-group-id]");
      if (!groupRow || event.target.closest("a,button,input")) return;
      try {
        const members = await json(
          "/api/v1/owner/groups/" +
            encodeURIComponent(groupRow.dataset.modalGroupId) +
            "/members",
        );
        showModal(
          "Участники группы №" + esc(groupRow.dataset.number || ""),
          members.length
            ? '<table class="office-table"><tr><th>Имя</th><th>Email</th><th>Класс</th><th>Марафон</th></tr>' +
                members
                  .map(
                    (member) =>
                      "<tr><td>" +
                      personName(member) +
                      "</td><td>" +
                      esc(member.email) +
                      "</td><td>" +
                      participantClass(member) +
                      "</td><td>" +
                      marathonMark(member) +
                      "</td></tr>",
                  )
                  .join("") +
                "</table>"
            : "<p>Участников пока нет.</p>",
        );
      } catch (error) {
        showError("Ошибка загрузки", error, "Не удалось загрузить участников.");
      }
    });
    modal.addEventListener("cancel", (event) => {
      event.preventDefault();
      if (restorePickerState) restorePickerState();
      else closeModal();
    });
  }
  const setRows = (kind, rows, render, empty = "Нет данных") => {
    const body = root.querySelector('[data-table="' + kind + '"]');
    if (!body) return;
    body.innerHTML = rows.length
      ? rows.map(render).join("")
      : `<tr><td colspan="${body.closest("table").tHead?.rows[0]?.cells.length || 1}">${esc(empty)}</td></tr>`;
    if (rows.length && body.closest(".office-record-table")) {
      const headers = body.closest("table").tHead.rows[0].cells;
      for (const row of body.rows) {
        for (const cell of row.cells) cell.dataset.label = headers[cell.cellIndex].textContent;
      }
    }
    decorateActionButtons(body);
  };
  const load = async (kind, url, render, empty) => {
    try {
      const payload = await json(url);
      const rows = Array.isArray(payload)
        ? payload
        : (payload && payload.data) || [];
      setRows(kind, rows, render, empty);
    } catch (error) {
      setRows(
        kind,
        [],
        () => "",
        errorMessage(error, "Не удалось загрузить данные"),
      );
      showError("Ошибка загрузки", error, "Не удалось загрузить данные");
    }
  };
  const personName = (row) =>
    esc([row.surname, row.name].filter(Boolean).join(" ") || "—");
  const groupLabel = (row) =>
    row.special ? (row.name || row.note) :
      `Поток №${row.flow_number} · Группа №${row.number}${row.note ? " · " + row.note : ""}`;
  const participantURL = (id) => "/api/v1/owner/participants/" + encodeURIComponent(id);
  const orderStatus = (row) => {
    const refund = String(row.refund_status || "").toLowerCase();
    if (refund === "succeeded") return "Возвращён";
    if (refund === "pending") return "Возврат выполняется";
    if (refund === "failed" || refund === "canceled") return "Возврат не выполнен";
    const statuses = {
      SUCCESS: "Оплачен",
      PAID: "Оплачен",
      PENDING: "Ожидает оплаты",
      CANCELED: "Отменён",
      CANCELLED: "Отменён",
      FAILED: "Ошибка оплаты",
    };
    return statuses[String(row.status || "").toUpperCase()] || row.status || "—";
  };
  const refundAction = (row) => {
    const refund = String(row.refund_status || "").toLowerCase();
    if (refund === "succeeded" || refund === "pending") return esc(orderStatus(row));
    if (String(row.status || "").toUpperCase() !== "SUCCESS") return "—";
    const label = refund === "failed" || refund === "canceled" ? "Повторить возврат" : "Вернуть";
    return '<button class="btn office-refund-order" data-id="' + esc(row.id) + '" type="button">' + label + "</button>";
  };
  const classCounts = (row) => {
    const total = esc(row.member_count ?? 0);
    const badges = (row.class_counts || []).map((item) => {
      const label = esc(item.name || "Без класса");
      return `<li class="class-count" title="${label}">
        <span class="sr-only">${label}: </span><span>${esc(item.count)}</span>
        <span class="count-symbol" aria-hidden="true">${esc(item.symbol?.trim() || "?")}</span></li>`;
    });
    return `<ul class="class-counts" aria-label="Участники по классам">
      <li class="class-count count-total" title="Всего участников"><span class="sr-only">Всего: </span>${total}</li>
      ${badges.join("")}</ul>`;
  };
  const participantClass = (row) => {
    const name = esc(row.student_class || "Без класса");
    return `<span class="participant-class" title="${name}">
      <span aria-hidden="true">${esc(row.class_symbol?.trim() || "?")}</span><span class="sr-only">${name}</span></span>`;
  };
  const marathonMark = (row) => {
    const label = row.marathon_completed ? "Марафон пройден" : "Марафон не пройден";
    return `<span class="marathon-mark" role="img" aria-label="${label}" title="${label}">${row.marathon_completed ? tableIcon("check") : ""}</span>`;
  };
  const idsFrom = (value) =>
    String(value || "")
      .split(",")
      .map((item) => item.trim())
      .filter(Boolean);
  const categoryTabs = root.querySelector("[data-service-category-tabs]");
  const canReorderCategories = root.dataset.role === "owner";
  let serviceCategoryID = new URLSearchParams(location.search).get("category");
  let serviceCategories = [];
  let activeServices = [];
  let archivedServices = [];
  let categorySortPending = false;
  const servicePrice = (price, fallback) => price > 0 ? esc(price) + " ₽" : fallback;
  const renderServiceRow = (row) => `
    <tr draggable="true" data-id="${esc(row.id)}">
      <td class="office-drag-cell"><span class="drag-handle" title="Перетащить">${tableIcon("grip")}</span></td>
      <td>${esc(row.title)}</td>
      <td>${servicePrice(row.price, "Договорная")}</td>
      <td>${servicePrice(row.price > 0 ? row.old_price : 0, "—")}</td>
      <td>
        <button class="btn office-edit-service" data-id="${esc(row.id)}" type="button">Изменить</button>
        <button class="btn office-service-archive" data-id="${esc(row.id)}" type="button">В архив</button>
      </td>
    </tr>`;
  const renderArchivedService = (row) => `
    <tr>
      <td>${esc(row.title)}</td>
      <td>${servicePrice(row.price, "Договорная")}</td>
      <td>${servicePrice(row.price > 0 ? row.old_price : 0, "—")}</td>
      <td>${esc(row.category_name || "—")}</td>
      <td><button class="btn office-service-restore" data-id="${esc(row.id)}" type="button">Восстановить</button></td>
    </tr>`;
  const renderServiceCategory = () => {
    const tabs = [...serviceCategories];
    if (activeServices.some((row) => !row.category_id)) {
      tabs.push({ id: "", name: "Без категории" });
    }
    if (!tabs.some((category) => category.id === serviceCategoryID)) {
      serviceCategoryID = tabs[0]?.id ?? "";
    }
    categoryTabs.innerHTML = tabs.map((category) => {
      const active = category.id === serviceCategoryID;
      const draggable = canReorderCategories && Boolean(category.id);
      return `
        <button type="button" role="tab" id="office-category-${esc(category.id)}"
          data-category-id="${esc(category.id)}" aria-controls="office-services-panel"
          aria-selected="${active}" tabindex="${active ? 0 : -1}"
          ${draggable ? 'draggable="true" aria-keyshortcuts="Alt+ArrowLeft Alt+ArrowRight"' : ""}>
          ${draggable ? '<span class="drag-handle" data-category-grip>' + tableIcon("grip") + "</span>" : ""}
          ${esc(category.name)}
        </button>`;
    }).join("");
    const panel = root.querySelector("#office-services-panel");
    if (tabs.length) {
      panel.setAttribute("aria-labelledby", "office-category-" + serviceCategoryID);
    } else {
      panel.removeAttribute("aria-labelledby");
    }
    root.querySelector("[data-category-sort-hint]").hidden = !canReorderCategories || serviceCategories.length < 2;
    setRows(
      "services",
      activeServices.filter((row) => row.category_id === serviceCategoryID),
      renderServiceRow,
      "В этой категории пока нет услуг.",
    );
  };
  const loadServices = async () => {
    const archive = root.querySelector("[data-open-service-archive]");
    archive.disabled = true;
    try {
      const [rows, categories] = await Promise.all([
        json("/api/v1/owner/services"),
        json("/api/v1/owner/categories"),
      ]);
      serviceCategories = categories;
      activeServices = rows.filter((row) => !row.archived);
      archivedServices = rows.filter((row) => row.archived);
      renderServiceCategory();
      archive.disabled = false;
    } catch (error) {
      setRows("services", [], () => "", "Не удалось загрузить услуги.");
      showError("Ошибка загрузки услуг", error, "Не удалось загрузить услуги");
    }
  };
  const selectServiceCategory = (id, focus) => {
    serviceCategoryID = id;
    const url = new URL(location.href);
    url.searchParams.set("category", id);
    history.replaceState(null, "", url);
    renderServiceCategory();
    if (focus) document.getElementById("office-category-" + id)?.focus();
  };
  const saveCategoryMove = async (sourceID, targetID, after, restoreFocus) => {
    if (categorySortPending || !sourceID || !targetID || sourceID === targetID) return;
    const source = serviceCategories.find((category) => category.id === sourceID);
    const next = serviceCategories.filter((category) => category !== source);
    const target = next.findIndex((category) => category.id === targetID);
    if (!source || target < 0) return;
    next.splice(target + (after ? 1 : 0), 0, source);
    if (next.every((category, index) => category === serviceCategories[index])) return;
    categorySortPending = true;
    try {
      await json("/api/v1/owner/categories/reorder", {
        method: "PATCH",
        headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf },
        body: JSON.stringify({ ids: next.map((category) => category.id) }),
      });
      serviceCategories = next;
      renderServiceCategory();
      if (restoreFocus) document.getElementById("office-category-" + sourceID)?.focus();
    } catch (error) {
      await loadServices();
      showError("Ошибка сохранения", error, "Не удалось сохранить порядок категорий.");
    } finally {
      categorySortPending = false;
    }
  };
  if (categoryTabs) {
    categoryTabs.addEventListener("click", (event) => {
      const tab = event.target.closest("[data-category-id]");
      if (tab) selectServiceCategory(tab.dataset.categoryId, true);
    });
    categoryTabs.addEventListener("keydown", (event) => {
      const tabs = Array.from(categoryTabs.querySelectorAll("[data-category-id]"));
      const index = tabs.indexOf(event.target);
      if (index < 0) return;
      const direction = event.key === "ArrowLeft" ? -1 : event.key === "ArrowRight" ? 1 : 0;
      if (event.altKey && canReorderCategories && direction) {
        event.preventDefault();
        const target = tabs[index + direction];
        if (target) saveCategoryMove(event.target.dataset.categoryId, target.dataset.categoryId, direction > 0, true);
        return;
      }
      const next = direction
        ? (index + direction + tabs.length) % tabs.length
        : event.key === "Home" ? 0 : event.key === "End" ? tabs.length - 1 : -1;
      if (next < 0) return;
      event.preventDefault();
      selectServiceCategory(tabs[next].dataset.categoryId, true);
    });
    root.querySelector("[data-open-service-archive]").addEventListener("click", () => {
      showModal("Архив услуг", archivedServices.length ? `
        <div class="office-table-wrap">
          <table class="office-table">
            <thead><tr><th>Название</th><th>Цена</th><th>Старая цена</th><th>Категория</th><th></th></tr></thead>
            <tbody>${archivedServices.map(renderArchivedService).join("")}</tbody>
          </table>
        </div>` : '<p class="office-muted">Архивных услуг пока нет.</p>');
    });
  }
  if (categoryTabs && canReorderCategories) {
    let draggedTab;
    const highlight = (tab) => {
      categoryTabs.querySelector(".drop-target")?.classList.remove("drop-target");
      if (tab && draggedTab && tab !== draggedTab) tab.classList.add("drop-target");
    };
    const finishDrag = (target, clientX) => {
      if (target && draggedTab && target !== draggedTab) {
        const rect = target.getBoundingClientRect();
        saveCategoryMove(draggedTab.dataset.categoryId, target.dataset.categoryId, clientX > rect.left + rect.width / 2);
      }
      highlight();
      draggedTab?.classList.remove("is-dragging");
      draggedTab = undefined;
    };
    categoryTabs.addEventListener("dragstart", (event) => {
      draggedTab = event.target.closest('[draggable="true"]');
      if (!draggedTab) return;
      draggedTab.classList.add("is-dragging");
      event.dataTransfer.effectAllowed = "move";
      event.dataTransfer.setData("text/plain", draggedTab.dataset.categoryId);
    });
    categoryTabs.addEventListener("dragover", (event) => {
      if (!draggedTab) return;
      event.preventDefault();
      highlight(event.target.closest('[draggable="true"]'));
    });
    categoryTabs.addEventListener("drop", (event) => {
      if (!draggedTab) return;
      event.preventDefault();
      finishDrag(event.target.closest('[draggable="true"]'), event.clientX);
    });
    categoryTabs.addEventListener("dragend", () => finishDrag());
    categoryTabs.addEventListener("pointerdown", (event) => {
      const handle = event.target.closest("[data-category-grip]");
      if (event.pointerType !== "touch" || !handle) return;
      draggedTab = handle.closest('[draggable="true"]');
      handle.setPointerCapture(event.pointerId);
      draggedTab.classList.add("is-dragging");
    });
    const touchTarget = (event) => {
      const target = document.elementFromPoint(event.clientX, event.clientY)?.closest('[draggable="true"]');
      return target?.parentElement === categoryTabs ? target : undefined;
    };
    categoryTabs.addEventListener("pointermove", (event) => {
      if (event.pointerType === "touch" && draggedTab) highlight(touchTarget(event));
    });
    categoryTabs.addEventListener("pointerup", (event) => {
      if (event.pointerType === "touch" && draggedTab) finishDrag(touchTarget(event), event.clientX);
    });
    categoryTabs.addEventListener("pointercancel", (event) => {
      if (event.pointerType === "touch") finishDrag();
    });
  }
  const specialGroups = subtab === "special-groups";
  const distributionQueue = { "new-students": "students", "new-clients": "clients" }[subtab];
  const loadDistributionCounts = async () => {
    try {
      const counts = await json("/api/v1/owner/newcomers/counts");
      for (const badge of root.querySelectorAll("[data-distribution-count]")) {
        badge.textContent = " (" + counts[badge.dataset.distributionCount] + ")";
      }
    } catch {
      for (const badge of root.querySelectorAll("[data-distribution-count]")) {
        badge.textContent = " (—)";
      }
    }
  };
  const pendingChatStates = new Set(["pending", "creating", "link_pending", "linking"]);
  const groupChatMarkup = (group) => {
    if (group.chat_url) {
      return `<a href="${esc(group.chat_url)}" target="_blank" rel="noopener noreferrer">Открыть чат</a>`;
    }
    if (pendingChatStates.has(group.chat_state)) return "Создаётся…";
    if (group.chat_state === "uncertain") return "Проверьте чат в Телемосте";
    const label = group.chat_state === "failed" ? "Повторить" : "Создать чат";
    return `<button class="btn" type="button" data-retry-chat="${esc(group.id)}">${label}</button>`;
  };
  const groupChatCell = (group) => `<td data-group-chat="${esc(group.id)}"
    data-chat-state="${esc(group.chat_state)}">${groupChatMarkup(group)}</td>`;
  const groupTeacherCell = (group) => `<td><button class="btn office-icon-action" type="button"
    data-group-teachers="${esc(group.id)}" aria-label="Преподаватели группы (${esc(group.teacher_count)})">
    ${esc(group.teacher_count)}</button></td>`;
  const groupCalendarCell = (group) => {
    if (group.calendar_name && !isOwner) {
      return `<td><a href="https://calendar.yandex.ru/" target="_blank" rel="noopener noreferrer" title="${esc(group.calendar_name)}">Открыть</a></td>`;
    }
    const defaultName = group.special ? group.name : `${group.number} Группа ${group.flow_number} Поток`;
    const action = group.calendar_name ? "Изменить" : "Создать";
    return `<td><button class="btn" type="button" data-calendar-group="${esc(group.id)}"
      data-calendar-name="${esc(group.calendar_name)}" data-calendar-default="${esc(defaultName)}"
      aria-label="${action} календарь группы ${esc(defaultName)}">${action}</button></td>`;
  };
  const updateChatCells = (rows) => {
    const groups = new Map(rows.map((group) => [group.id, group]));
    for (const cell of document.querySelectorAll("[data-group-chat]")) {
      const group = groups.get(cell.dataset.groupChat);
      if (group && group.chat_state !== cell.dataset.chatState) {
        cell.dataset.chatState = group.chat_state;
        cell.innerHTML = groupChatMarkup(group);
      }
    }
  };
  if (subtab === "flows" || subtab === "groups" || specialGroups) {
    let refreshingChats = false;
    window.setInterval(async () => {
      const cells = [...document.querySelectorAll("[data-group-chat]")];
      if (refreshingChats || !cells.some((cell) => pendingChatStates.has(cell.dataset.chatState))) return;
      refreshingChats = true;
      try {
        updateChatCells(await json("/api/v1/owner/groups"));
      } catch {
        // Keep the current status until the next refresh.
      } finally {
        refreshingChats = false;
      }
    }, 3500);
    document.addEventListener("click", async (event) => {
      const button = event.target.closest("[data-retry-chat]");
      if (!button) return;
      button.disabled = true;
      try {
        await json("/api/v1/owner/groups/" + encodeURIComponent(button.dataset.retryChat) + "/chat/retry", {
          method: "POST",
          headers: { "X-CSRF-Token": csrf },
        });
        updateChatCells(await json("/api/v1/owner/groups"));
      } catch (error) {
        showError("Чат группы", error, "Не удалось запланировать создание чата.");
      } finally {
        button.disabled = false;
      }
    });
  }
  const loadClients = () => {
    loadDistributionCounts();
    if (subtab === "flows")
      load(
        "flows",
        "/api/v1/owner/flows",
        (row, index) =>
          '<tr data-id="' +
          esc(row.id) +
          '" data-number="' +
          esc(row.number) +
          '" tabindex="0" role="button"><td>' +
          esc(row.number) +
          "</td><td>" +
          esc(row.note || row.name) +
          "</td><td>" +
          esc(row.group_count) +
          "</td><td>" +
          esc(row.member_count) +
          "</td><td>" +
          esc(formatOfficeDate(row.created_at)) +
          "</td><td>" +
          esc(formatOfficeDate(row.completed_at)) +
          '</td><td><button class="btn office-edit-flow" data-id="' +
          esc(row.id) +
          '" type="button">Изменить</button></td></tr>',
      );
    if (subtab === "groups" || specialGroups)
      load(
        "groups",
        "/api/v1/owner/groups?kind=" + (specialGroups ? "special" : "regular"),
        (row) => `<tr data-id="${esc(row.id)}" data-number="${esc(row.number)}" data-title="${esc(row.name)}" tabindex="0" role="button">
          ${row.special ? `<td>${esc(row.name)}</td>` :
            `<td>${esc(row.flow_number)}</td><td>${esc(row.number)}</td><td>${esc(row.note || "—")}</td>`}
          <td class="group-count-cell">${classCounts(row)}</td>
          ${groupTeacherCell(row)}
          ${groupChatCell(row)}
          ${groupCalendarCell(row)}
          <td><button class="btn office-edit-group" data-id="${esc(row.id)}" type="button">Изменить</button></td>
        </tr>`,
      );
    if (subtab === "participants")
      load(
        "participants",
        "/api/v1/owner/participants",
        (row) => `
          <tr data-id="${esc(row.id)}" ${isOwner ? 'tabindex="0" role="button"' : ""}>
            <td class="participant-name">${esc(row.name || "—")}</td>
            <td class="participant-surname">${esc(row.surname || "—")}</td>
            <td class="participant-email">${esc(row.email)}</td>
            <td>${row.business_type === "student" ? "Студент" : "Клиент"}</td>
            <td>${participantClass(row)}</td>
            <td>${marathonMark(row)}</td>
            <td>${esc(formatOfficeDate(row.created_at))}</td>
            <td class="participant-note"><span title="${esc(row.note)}">${esc(row.note || "—")}</span></td>
            <td><button class="btn office-icon-action office-participant-groups" data-id="${esc(row.id)}" type="button"
              title="Открыть список групп" aria-label="Группы участника (${esc(row.group_count)})">${esc(row.group_count)}</button></td>
            <td>${row.moodle_profile_url
              ? `<a class="btn office-icon-action" href="${esc(row.moodle_profile_url)}" target="_blank" rel="noopener noreferrer"
                   aria-label="Открыть профиль Moodle" title="Открыть профиль Moodle">${tableIcon("external")}</a>`
              : `<button class="btn office-icon-action" type="button" aria-label="Аккаунт Moodle ещё не создан"
                   title="Аккаунт Moodle ещё не создан" disabled>${tableIcon("external")}</button>`}</td>
            <td class="participant-actions">${root.dataset.role === "owner" ? `<div>
              <button class="btn office-edit-participant" data-id="${esc(row.id)}" type="button">Изменить</button>
              <button class="btn office-delete-participant" data-id="${esc(row.id)}" type="button">Удалить</button></div>` : ""}</td>
          </tr>`,
      );
    if (distributionQueue)
      load(
        "newcomers",
        "/api/v1/owner/newcomers/" + distributionQueue,
        (row) => `
          <tr data-selectable-row data-newcomer-row>
            <td><input type="checkbox" data-newcomer="${esc(row.id)}" aria-label="Выбрать: ${esc(row.email)}"></td>
            <td>${esc(row.name || "—")}</td>
            <td>${esc(row.surname || "—")}</td>
            <td>${esc(row.email)}</td>
            <td>${esc(row.service_title)}</td>
          </tr>`,
      );
  };
  const loadContent = () => {
    if (subtab === "homepage") {
      const form = root.querySelector("[data-homepage-form]");
      json("/api/v1/owner/homepage")
        .then((row) => {
          Object.keys(row).forEach((key) => {
            const field = form && form.elements.namedItem(key);
            if (field) field.value = row[key] || "";
          });
        })
        .catch((error) => {
          if (form)
            form.insertAdjacentHTML(
              "afterbegin",
              '<p class="office-muted">' +
                esc(errorMessage(error, "Не удалось загрузить содержание")) +
                "</p>",
            );
          showError(
            "Ошибка загрузки",
            error,
            "Не удалось загрузить содержание",
          );
        });
      if (form)
        form.addEventListener("submit", async (event) => {
          event.preventDefault();
          const data = Object.fromEntries(new FormData(form).entries());
          try {
            await json("/api/v1/owner/homepage", {
              method: "PATCH",
              headers: {
                "Content-Type": "application/json",
                "X-CSRF-Token": csrf,
              },
              body: JSON.stringify(data),
            });
            showModal(
              "Содержание сохранено",
              "<p>Изменения опубликованы на главной странице.</p>",
            );
          } catch (error) {
            showError(
              "Ошибка сохранения",
              error,
              "Не удалось сохранить содержание.",
            );
          }
        });
    }
    if (subtab === "reviews")
      load(
        "reviews",
        "/api/v1/owner/reviews",
        (row) =>
          "<tr><td>" +
          esc(row.author) +
          '</td><td><span class="office-review-text" title="' +
          esc(row.body) +
          '">' +
          esc(row.body) +
          "</span></td><td>" +
          (row.source_url
            ? '<a href="' +
              esc(row.source_url) +
              '" target="_blank" rel="noopener">Источник</a>'
            : "—") +
          "</td><td>" +
          (row.visible ? "Да" : "Нет") +
          '</td><td><button class="btn office-edit-review" data-id="' +
          esc(row.id) +
          '" type="button">Изменить</button> <button class="btn office-delete-review" data-id="' +
          esc(row.id) +
          '" type="button">Удалить</button></td></tr>',
      );
    if (subtab === "services") loadServices();
    if (subtab === "moodle")
      load(
        "courses",
        "/api/v1/owner/courses",
        (row) =>
          "<tr><td>" +
          esc(row.name) +
          "</td><td>" +
          (row.url
            ? '<a href="' +
              esc(row.url) +
              '" target="_blank" rel="noopener noreferrer">Открыть курс</a>'
            : "—") +
          "</td></tr>",
      );
  };
  const loadRoles = () => {
    if (subtab === "categories")
      load(
        "categories",
        "/api/v1/owner/categories",
        (row) =>
          "<tr><td>" +
          esc(row.name) +
          '</td><td><div class="category-flags"><span>' +
          (row.makes_student ? "✓ Делает студентом" : "— Не делает студентом") +
          "</span><span>" +
          (row.requires_group ? "✓ Требует группу" : "— Группа не требуется") +
          "</span><span>" +
          (row.allow_repeat_purchase ? "✓ Можно купить повторно" : "— Разовая покупка") +
          "</span><span>" +
          (row.requires_calendar ? "✓ Требует календарь" : "— Календарь не требуется") +
          "</span></div>" +
          '</td><td><button class="btn office-edit-category" data-id="' +
          esc(row.id) +
          '" type="button">Изменить</button> <button class="btn office-delete-category" data-id="' +
          esc(row.id) +
          '" type="button">Удалить</button></td></tr>',
      );
    if (subtab === "classes")
      load(
        "classes",
        "/api/v1/owner/classes",
        (row) =>
          "<tr><td>" +
          esc(row.name) +
          "</td><td>" +
          esc(row.symbol) +
          '</td><td><button class="btn office-edit-class" data-id="' +
          esc(row.id) +
          '" type="button">Изменить</button></td></tr>',
      );
  };
  const loadOrganization = () => {
    if (subtab === "employees" || subtab === "teachers") {
      const teacher = subtab === "teachers";
      load(subtab, "/api/v1/owner/" + subtab, (row) => `<tr>
        <td>${esc(row.name || "—")}</td><td>${esc(row.surname || "—")}</td>
        <td>${esc(row.email)}</td><td>${esc(row.yandex_email || "—")}</td>
        <td><button class="btn ${teacher ? "office-edit-teacher" : "office-edit-employee"}" data-id="${esc(row.id)}" type="button">Изменить</button>
        ${teacher ? `<button class="btn office-delete-teacher" data-id="${esc(row.id)}" type="button">Удалить</button>` : ""}</td>
      </tr>`);
    }
    if (subtab === "orders")
      load(
        "orders",
        "/api/v1/purchases",
        (row) =>
          "<tr><td>" +
          esc(formatOfficeDate(row.created_at)) +
          "</td><td>" +
          esc(row.service_title) +
          "</td><td>" +
          esc(orderStatus(row)) +
          "</td><td>" +
          refundAction(row) +
          "</td></tr>",
      );
  };
  if (root.dataset.activeTab === "clients") loadClients();
  if (root.dataset.activeTab === "content") loadContent();
  if (root.dataset.activeTab === "roles") loadRoles();
  if (root.dataset.activeTab === "organization") loadOrganization();

  const pickerConfig = {
    flow: {
      url: "/api/v1/owner/flows",
      title: "Выбрать поток",
      multiple: false,
      label: (row) => row.name,
    },
    "newcomer-group": {
      url: "/api/v1/owner/groups?kind=" + (distributionQueue === "clients" ? "special" : "regular"),
      title: "Выбрать группу",
      multiple: false,
      label: groupLabel,
    },
    "teacher-groups": {
      url: "/api/v1/owner/groups",
      title: "Выбрать группы преподавателя",
      multiple: true,
      label: groupLabel,
    },
    "participant-groups": {
      url: "/api/v1/owner/groups",
      title: "Добавить в группы",
      multiple: true,
      label: groupLabel,
    },
    category: {
      url: "/api/v1/owner/categories",
      title: "Выбрать категорию",
      multiple: false,
      label: (row) => row.name,
    },
    class: {
      url: "/api/v1/owner/classes",
      title: "Выбрать класс",
      multiple: false,
      label: (row) => (row.symbol ? row.symbol + " " : "") + row.name,
    },
    course: {
      url: "/api/v1/owner/courses",
      title: "Выбрать курсы Moodle",
      multiple: true,
      label: (row) => row.name,
    },
    review: {
      url: "/api/v1/owner/reviews",
      title: "Выбрать отзывы",
      multiple: true,
      label: (row) => row.author + ": " + row.body,
    },
  };
  const openPicker = async (kind, form) => {
    const config = pickerConfig[kind];
    if (!config) return;
    try {
      const rows = await json(config.url);
      if (!form.isConnected || form.querySelector('button[type="submit"]')?.disabled) return;
      const valueField = form.querySelector(
        '[data-picker-value="' + kind + '"]',
      );
      const selected = new Set(idsFrom(valueField && valueField.value));
      const locked = new Set(idsFrom(valueField?.dataset.lockedIds));
      const previousChildren = Array.from(modalBody.childNodes);
      const previousTitle = modalTitle.textContent;
      const wasOpen = modal.open;
      const opener = document.activeElement;
      const type = config.multiple ? "checkbox" : "radio";
      const restorePicker = () => {
        modalBody.innerHTML = "";
        previousChildren.forEach((child) => modalBody.appendChild(child));
        modalTitle.textContent = previousTitle;
        if (restorePickerState === restorePicker) restorePickerState = null;
        if (!wasOpen && modal.open) modal.close();
        if (opener && opener.isConnected) opener.focus();
      };
      showModal(
        config.title,
        '<form class="office-form" data-picker-form><div class="office-table-wrap"><table class="office-table office-selection-table"><thead><tr><th aria-label="Выбор"></th><th>Запись</th></tr></thead><tbody>' +
          rows
            .map(
              (row) =>
                '<tr><td><input type="' +
                type +
                '" name="picker" value="' +
                esc(row.id) +
                '" aria-label="' + esc(config.label(row)) + '"' +
                (selected.has(row.id) ? " checked" : "") +
                (locked.has(row.id) ? " disabled" : "") +
                "></td><td>" +
                esc(config.label(row)) +
                "</td></tr>",
            )
            .join("") +
          '</tbody></table></div><div class="office-form-actions"><button class="btn" type="submit">Выбрать</button><button class="btn" type="button" data-picker-cancel>Отмена</button></div></form>',
        true,
      );
      restorePickerState = restorePicker;
      modalBody
        .querySelectorAll("[data-picker-form] tbody tr")
        .forEach((row) => {
          const input = row.querySelector('input[name="picker"]');
          if (!input) return;
          row.classList.toggle("is-selected", input.checked);
          row.addEventListener("click", (event) => {
            if (input.disabled) return;
            if (event.target !== input)
              input.checked = input.type === "radio" ? true : !input.checked;
            if (input.type === "radio")
              row
                .closest("tbody")
                .querySelectorAll('input[name="picker"]')
                .forEach((option) =>
                  option
                    .closest("tr")
                    .classList.toggle("is-selected", option.checked),
                );
            else row.classList.toggle("is-selected", input.checked);
          });
        });
      const pickerForm = modalBody.querySelector("[data-picker-form]");
      pickerForm.addEventListener("click", (event) => {
        if (event.target.closest("[data-picker-cancel]")) {
          restorePicker();
        }
      });
      pickerForm.addEventListener("submit", (event) => {
        event.preventDefault();
        const values = Array.from(
          event.target.querySelectorAll('input[name="picker"]:checked'),
        ).map((input) => input.value);
        valueField.value = values.join(",");
        const label = form.querySelector('[data-picker-label="' + kind + '"]');
        if (label)
          label.textContent = values.length
            ? config.multiple
              ? values.length + " выбрано"
              : config.label(rows.find((row) => row.id === values[0]))
            : "Не выбрано";
        restorePicker();
      });
    } catch (error) {
      const status = form.querySelector("[data-participant-status], [data-service-status], [data-edit-status]");
      if (status) {
        status.textContent = errorMessage(error, "Не удалось загрузить записи для выбора.");
        status.classList.add("is-error");
        return;
      }
      showError(
        "Ошибка загрузки",
        error,
        "Не удалось загрузить записи для выбора.",
      );
    }
  };
  const bindPickerButtons = (container) =>
    container
      .querySelectorAll("[data-picker-open]")
      .forEach((button) =>
        button.addEventListener("click", () =>
          openPicker(button.dataset.pickerOpen, button.closest("form")),
        ),
      );
  bindPickerButtons(root);
  const sortable = root.querySelector("[data-sortable]");
  if (sortable) {
    sortable.addEventListener("dragstart", (event) => {
      const row = event.target.closest("tr[draggable]");
      if (!row) return;
      row.classList.add("is-dragging");
      event.dataTransfer.effectAllowed = "move";
      event.dataTransfer.setData("text/plain", row.dataset.id);
    });
    sortable.addEventListener("dragend", (event) => {
      const row = event.target.closest("tr[draggable]");
      if (row) row.classList.remove("is-dragging");
      sortable
        .querySelectorAll(".drop-target")
        .forEach((item) => item.classList.remove("drop-target"));
    });
    sortable.addEventListener("dragover", (event) => {
      event.preventDefault();
      const row = event.target.closest("tr[draggable]");
      if (row) row.classList.add("drop-target");
    });
    sortable.addEventListener("drop", async (event) => {
      event.preventDefault();
      const target = event.target.closest("tr[draggable]");
      const id = event.dataTransfer.getData("text/plain");
      const source = sortable.querySelector(
        'tr[data-id="' + CSS.escape(id) + '"]',
      );
      if (!target || !source || target === source) return;
      const rect = target.getBoundingClientRect();
      target.parentNode.insertBefore(
        source,
        event.clientY < rect.top + rect.height / 2
          ? target
          : target.nextSibling,
      );
      const ids = Array.from(sortable.querySelectorAll("tr[data-id]")).map(
        (row) => row.dataset.id,
      );
      try {
        await json("/api/v1/owner/services/reorder", {
          method: "PATCH",
          headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf },
          body: JSON.stringify({ ids, category_id: serviceCategoryID }),
        });
      } catch (error) {
        showError(
          "Ошибка сохранения",
          error,
          "Не удалось сохранить порядок услуг.",
        );
      }
      loadServices();
    });
  }

  const servicePickerMarkup = (kind, label, value, summary) => `
    <div class="office-picker">
      <input type="hidden" name="${kind}" data-picker-value="${kind}" value="${esc(value)}">
      <button class="btn" type="button" data-picker-open="${kind}">${label}</button>
      <span class="office-picker-value" data-picker-label="${kind}">${esc(summary || "Не выбрано")}</span>
    </div>`;
  const linkSummary = (ids) => ids.length ? ids.length + " выбрано" : "";
  const sendServiceForm = (url, method, data, file, progress, signal) => {
    const headers = { "X-CSRF-Token": csrf };
    if (!file) {
      return json(url, {
        method, signal,
        headers: { ...headers, "Content-Type": "application/json" },
        body: JSON.stringify(data),
      });
    }
    const body = new FormData();
    body.append("service", JSON.stringify(data));
    body.append("image", file);
    return new Promise((resolve, reject) => {
      const request = new XMLHttpRequest();
      request.open(method, url);
      request.setRequestHeader("X-CSRF-Token", csrf);
      signal.addEventListener("abort", () => request.abort(), { once: true });
      request.upload.addEventListener("progress", (event) => {
        if (event.lengthComputable) progress.value = event.loaded / event.total * 100;
      });
      request.addEventListener("load", () => {
        if (request.status === 200 || request.status === 201) resolve();
        else reject(new Error(request.responseText.trim() || "Не удалось отправить изображение."));
      });
      request.addEventListener("error", () => reject(new Error("Не удалось отправить изображение. Проверьте соединение.")));
      request.addEventListener("abort", () => reject(new DOMException("Загрузка отменена", "AbortError")));
      request.send(body);
    });
  };
  const showServiceForm = (row, { course = [], review = [] } = {}) => {
    const categoryID = row ? row.category_id : serviceCategoryID;
    const category = serviceCategories.find((item) => item.id === categoryID);
    const savedImage = row?.image || "";
    showModal(row ? "Редактирование услуги" : "Добавить услугу", `
      <form class="office-form office-service-form" data-service-form>
        <label>Название<input name="title" required value="${esc(row?.title)}"></label>
        <label>Краткое описание<textarea name="short_desc">${esc(row?.short_desc)}</textarea></label>
        <label>Полное описание<textarea name="full_desc">${esc(row?.full_desc)}</textarea></label>
        <div class="office-image-field">
          <span>Изображение</span>
          <input type="file" accept="image/jpeg,image/png,image/webp,image/gif,.jpg,.jpeg,.png,.webp,.gif" hidden>
          <button type="button" class="office-image-drop" data-image-drop aria-describedby="service-image-hint">
            <span>Перетащите файл сюда или выберите на устройстве</span>
            <small id="service-image-hint">JPEG, PNG, WebP или GIF</small>
          </button>
          <div class="office-image-preview" data-image-preview hidden>
            <img alt="Предпросмотр изображения услуги">
            <button type="button" class="btn" data-image-replace>Заменить изображение</button>
            <button type="button" class="btn" data-image-remove>Убрать изображение</button>
          </div>
        </div>
        <div class="office-service-prices">
          <label>Цена<input name="price" type="number" min="0" value="${esc(row?.price)}" required></label>
          <label>Старая цена<input name="old_price" type="number" min="0" value="${esc(row?.old_price ?? 0)}"></label>
        </div>
        <div class="office-picker-grid">
          ${servicePickerMarkup("category", "Выбрать категорию", categoryID, category?.name)}
          ${servicePickerMarkup("class", "Выбрать класс", row?.class_id, row?.class_id ? "Выбрано" : "")}
          ${servicePickerMarkup("course", "Выбрать курсы Moodle", course.join(","), linkSummary(course))}
          ${servicePickerMarkup("review", "Выбрать отзывы", review.join(","), linkSummary(review))}
        </div>
        <progress class="office-image-progress" max="100" aria-label="Загрузка изображения" hidden></progress>
        <p class="office-form-status" role="status" data-service-status></p>
        <div class="office-form-actions">
          <button class="btn" type="submit">${row ? "Сохранить" : "Добавить услугу"}</button>
          <button class="btn" type="button" data-modal-close>Отмена</button>
        </div>
      </form>`);
    const form = modalBody.querySelector("[data-service-form]");
    const dropZone = form.querySelector("[data-image-drop]");
    const fileInput = form.querySelector('input[type="file"]');
    const preview = form.querySelector("[data-image-preview]");
    const image = preview.querySelector("img");
    const replaceImage = preview.querySelector("[data-image-replace]");
    const status = form.querySelector("[data-service-status]");
    const progress = form.querySelector("progress");
    let pendingUpload;
    let file;
    let previewURL;
    let removeImage = false;
    const setStatus = (text, error = false) => {
      status.textContent = text;
      status.classList.toggle("is-error", error);
    };
    const showPreview = (url) => {
      preview.hidden = !url;
      dropZone.hidden = Boolean(url);
      if (url) image.src = url;
      else image.removeAttribute("src");
    };
    const releasePreview = () => {
      if (previewURL) URL.revokeObjectURL(previewURL);
      previewURL = undefined;
    };
    cleanupServiceForm = () => {
      pendingUpload?.abort();
      releasePreview();
    };
    if (savedImage.startsWith("/media/services/")) showPreview(savedImage);
    const selectFile = (selected) => {
      if (!selected || pendingUpload) return;
      const valid = /^(image\/(jpeg|png|webp|gif))$/i.test(selected.type) ||
        (!selected.type && /\.(jpe?g|png|webp|gif)$/i.test(selected.name));
      if (!valid) {
        setStatus("Выберите изображение JPEG, PNG, WebP или GIF.", true);
        return;
      }
      setStatus("");
      releasePreview();
      file = selected;
      removeImage = false;
      previewURL = URL.createObjectURL(file);
      const restoreFocus = document.activeElement === dropZone;
      showPreview(previewURL);
      if (restoreFocus) replaceImage.focus();
    };
    fileInput.addEventListener("change", () => {
      selectFile(fileInput.files[0]);
      fileInput.value = "";
    });
    for (const button of [dropZone, replaceImage]) {
      button.addEventListener("click", () => fileInput.click());
    }
    for (const target of [dropZone, preview]) {
      target.addEventListener("dragover", (event) => {
        if (!event.dataTransfer.types.includes("Files")) return;
        event.preventDefault();
        target.classList.add("drop-target");
      });
      target.addEventListener("dragleave", () => target.classList.remove("drop-target"));
      target.addEventListener("drop", (event) => {
        event.preventDefault();
        target.classList.remove("drop-target");
        selectFile(event.dataTransfer.files[0]);
      });
    }
    preview.querySelector("[data-image-remove]").addEventListener("click", () => {
      releasePreview();
      file = undefined;
      removeImage = true;
      showPreview("");
      setStatus("");
      dropZone.focus();
    });
    bindPickerButtons(form);
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (pendingUpload) return;
      const data = Object.fromEntries(new FormData(form));
      if (!data.category) {
        setStatus("Выберите категорию услуги.", true);
        form.querySelector('[data-picker-open="category"]').focus();
        return;
      }
      const payload = {
        title: data.title,
        short_desc: data.short_desc,
        full_desc: data.full_desc,
        price: data.price,
        old_price: data.old_price,
        category_id: data.category,
        class_id: data.class,
        course_ids: idsFrom(data.course),
        review_ids: idsFrom(data.review),
        remove_image: removeImage,
      };
      const path = "/api/v1/owner/services" + (row ? "/" + encodeURIComponent(row.id) : "");
      const controller = new AbortController();
      pendingUpload = controller;
      const controls = form.querySelectorAll("button:not([data-modal-close]), input, textarea");
      controls.forEach((control) => { control.disabled = true; });
      progress.hidden = !file;
      progress.removeAttribute("value");
      setStatus(file ? "Загружаем изображение…" : "Сохраняем услугу…");
      try {
        await sendServiceForm(path, row ? "PATCH" : "POST", payload, file, progress, controller.signal);
        pendingUpload = undefined;
        if (controller.signal.aborted) return;
        closeModal();
        serviceCategoryID = payload.category_id;
        loadServices();
      } catch (error) {
        if (!controller.signal.aborted) setStatus(errorMessage(error, "Не удалось сохранить услугу."), true);
      } finally {
        pendingUpload = undefined;
        progress.hidden = true;
        controls.forEach((control) => { control.disabled = false; });
      }
    });
  };

  const showParticipantForm = async (row, groups = []) => {
    const classes = await json("/api/v1/owner/classes");
    const groupIDs = groups.map((group) => group.id);
    const assigned = new Set(groupIDs);
    showModal(row ? "Редактирование участника" : "Добавить участника", `
      <form class="office-form" data-participant-form>
        <div class="office-participant-fields">
          <label>Имя<input name="name" value="${esc(row?.name)}" ${row ? "" : "required"}></label>
          <label>Фамилия<input name="surname" value="${esc(row?.surname)}"></label>
        </div>
        <label>Email<input name="email" type="email" value="${esc(row?.email)}" required></label>
        <div class="office-participant-fields">
          <label>Класс<select name="class_id">
            <option value="">Без класса</option>
            ${classes.map((item) => `<option value="${esc(item.id)}" ${item.id === row?.class_id ? "selected" : ""}>${esc(item.name)}</option>`).join("")}
          </select></label>
          <label>Бизнес-тип<select name="business_type" required>
            <option value="client">Клиент</option>
            <option value="student" ${row?.business_type === "student" ? "selected" : ""}>Студент</option>
          </select></label>
        </div>
        <label>Заметка<textarea name="note" rows="3">${esc(row?.note)}</textarea></label>
        <label><input name="marathon_completed" type="checkbox" ${row?.marathon_completed ? "checked" : ""}> Марафон пройден</label>
        <div class="office-picker">
          <input type="hidden" name="groups" data-picker-value="participant-groups"
            value="${esc(groupIDs.join(","))}" data-locked-ids="${esc(groupIDs.join(","))}">
          <button type="button" class="btn" data-picker-open="participant-groups">Добавить в группы</button>
          <span class="office-picker-value" data-picker-label="participant-groups">${linkSummary(groupIDs) || "Не выбрано"}</span>
        </div>
        ${row ? "" : '<label>Пароль<input name="password" type="password" autocomplete="new-password" placeholder="Можно оставить пустым"></label>'}
        <p class="office-form-status" role="status" data-participant-status></p>
        <div class="office-form-actions">
          <button class="btn" type="submit">${row ? "Сохранить" : "Добавить участника"}</button>
          <button class="btn" type="button" data-modal-close>Отмена</button>
        </div>
      </form>`);
    const form = modalBody.querySelector("[data-participant-form]");
    const status = form.querySelector("[data-participant-status]");
    const submit = form.querySelector('[type="submit"]');
    bindPickerButtons(form);
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (submit.disabled) return;
      const { groups: selected, ...data } = Object.fromEntries(new FormData(form));
      data.marathon_completed = form.elements.marathon_completed.checked;
      data.group_ids = idsFrom(selected).filter((id) => !assigned.has(id));
      if (row && data.note === row.note) delete data.note;
      if (row && data.class_id === row.class_id) delete data.class_id;
      if (row && data.business_type === row.business_type) delete data.business_type;
      submit.disabled = true;
      status.textContent = "";
      try {
        const result = await json(row ? participantURL(row.id) : "/api/v1/owner/participants", {
          method: row ? "PATCH" : "POST",
          headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf },
          body: JSON.stringify(data),
        });
        if (form.isConnected && modal.open) {
          if (result?.warning) showModal("Участник сохранён", "<p>" + esc(result.warning) + "</p>");
          else closeModal();
        }
        loadClients();
      } catch (error) {
        status.textContent = errorMessage(error, "Не удалось сохранить участника.");
        status.classList.add("is-error");
      } finally {
        submit.disabled = false;
      }
    });
  };

  const editForm = (title, endpoint, fields, values, refresh, { method = "PATCH", groupChecks = false } = {}) => {
    const renderField = (field) => {
      const value = esc(values[field.name]);
      if (field.type === "checkbox") {
        return `<label><input name="${field.name}" type="checkbox" ${values[field.name] ? "checked" : ""}> ${field.label}</label>`;
      }
      if (field.type === "group-picker") {
        const ids = values[field.name] || [];
        return `<div class="office-picker">
          <input type="hidden" name="${field.name}" data-picker-value="teacher-groups" value="${esc(ids.join(","))}">
          <button type="button" class="btn" data-picker-open="teacher-groups">Выбрать группы</button>
          <span class="office-picker-value" data-picker-label="teacher-groups">${ids.length ? ids.length + " выбрано" : "Не выбрано"}</span>
        </div>`;
      }
      if (field.type === "textarea") {
        return `<label>${field.label}<textarea name="${field.name}" ${field.required ? "required" : ""}>${value}</textarea></label>`;
      }
      return `<label>${field.label}<input name="${field.name}" type="${field.type || "text"}" value="${value}" ${field.required ? "required" : ""}></label>`;
    };
    const checks = fields.filter((field) => field.type === "checkbox");
    const inputs = groupChecks
      ? fields.filter((field) => field.type !== "checkbox").map(renderField).join("") +
        `<div class="category-flags">${checks.map(renderField).join("")}</div>`
      : fields.map(renderField).join("");
    showModal(title, `<form class="office-form" data-modal-form>
      ${inputs}
      <p class="office-form-status is-error" role="alert" data-edit-status hidden></p>
      <button class="btn" type="submit">Сохранить</button>
    </form>`);
    const form = modalBody.querySelector("form");
    const status = form.querySelector("[role=alert]");
    const submit = form.querySelector('button[type="submit"]');
    bindPickerButtons(form);
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      if (submit.disabled) return;
      status.hidden = true;
      submit.disabled = true;
      const data = Object.fromEntries(new FormData(form).entries());
      checks.forEach(({ name }) => { data[name] = form.elements[name].checked; });
      if ("group_ids" in data) data.group_ids = idsFrom(data.group_ids);
      try {
        await json(endpoint, {
          method,
          headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf },
          body: JSON.stringify(data),
        });
        closeModal();
        refresh();
      } catch (error) {
        status.textContent = errorMessage(error, "Не удалось сохранить запись.");
        status.hidden = false;
      } finally {
        submit.disabled = false;
      }
    });
  };
  const staffFields = [
    { name: "name", label: "Имя", required: true },
    { name: "surname", label: "Фамилия", required: true },
    { name: "email", label: "Email", type: "email", required: true },
    { name: "yandex_email", label: "Yandex", type: "email", required: true },
  ];
  const teacherFields = [...staffFields, { name: "group_ids", type: "group-picker" }];
  document.addEventListener("click", async (event) => {
    const teachers = event.target.closest("[data-group-teachers]");
    if (teachers) {
      try {
        const rows = await json("/api/v1/owner/groups/" + encodeURIComponent(teachers.dataset.groupTeachers) + "/teachers");
        showModal("Преподаватели группы", rows.length
          ? `<div class="office-table-wrap"><table class="office-table">
              <thead><tr><th>Имя</th><th>Фамилия</th><th>Email</th><th>Yandex</th></tr></thead>
              <tbody>${rows.map((row) => `<tr><td>${esc(row.name)}</td><td>${esc(row.surname)}</td>
                <td>${esc(row.email)}</td><td>${esc(row.yandex_email)}</td></tr>`).join("")}</tbody>
            </table></div>`
          : "<p>Преподаватели ещё не назначены.</p>");
      } catch (error) {
        showError("Преподаватели группы", error, "Не удалось загрузить список.");
      }
      return;
    }
    const calendar = event.target.closest("[data-calendar-group]");
    if (!calendar) return;
    const { calendarGroup, calendarName, calendarDefault } = calendar.dataset;
    editForm(
      calendarName ? "Редактирование календаря" : "Создание календаря",
      "/api/v1/owner/groups/" + encodeURIComponent(calendarGroup) + "/calendar",
      [{ name: "name", label: "Название", required: true }],
      { name: calendarName || calendarDefault },
      loadClients,
      { method: calendarName ? "PATCH" : "POST" },
    );
  });
  root.addEventListener("click", async (event) => {
    const selectableRow = event.target.closest("tr[data-selectable-row]");
    if (selectableRow && !event.target.closest("a,button,input")) {
      const input = selectableRow.querySelector('input[type="checkbox"]');
      if (input) {
        input.checked = !input.checked;
        selectableRow.classList.toggle("is-selected", input.checked);
      }
      return;
    }
    const button = event.target.closest("button");
    if (button) {
      const id = button.dataset.id;
      try {
        if (button.matches("[data-add-teacher]")) {
          editForm("Добавить преподавателя", "/api/v1/owner/teachers", teacherFields, {}, loadOrganization, { method: "POST" });
          return;
        }
        if (button.matches(".office-edit-employee, .office-edit-teacher")) {
          const endpoint = button.matches(".office-edit-teacher") ? "/api/v1/owner/teachers" : "/api/v1/owner/employees";
          const rows = await json(endpoint);
          const person = rows.find((row) => row.id === id);
          if (!person) throw new Error("Запись не найдена.");
          const teacher = endpoint.endsWith("/teachers");
          const title = teacher ? "Редактирование преподавателя" : "Редактирование методиста";
          editForm(title, endpoint + "/" + encodeURIComponent(id), teacher ? teacherFields : staffFields, person, loadOrganization);
          return;
        }
        if (button.matches(".office-delete-teacher")) {
          if (!window.confirm("Удалить преподавателя?")) return;
          await json("/api/v1/owner/teachers/" + encodeURIComponent(id), {
            method: "DELETE", headers: { "X-CSRF-Token": csrf },
          });
          loadOrganization();
          return;
        }
        if (button.classList.contains("office-refund-order")) {
          button.disabled = true;
          await json(
            "/api/v1/owner/orders/" + encodeURIComponent(id) + "/refund",
            { method: "POST", headers: { "X-CSRF-Token": csrf } },
          );
          loadOrganization();
          return;
        }
        if (button.classList.contains("office-edit-participant")) {
          const [rows, groups] = await Promise.all([
            json("/api/v1/owner/participants"),
            json(participantURL(id) + "/groups"),
          ]);
          const row = rows.find((item) => item.id === id);
          if (!row) throw new Error("Участник не найден");
          await showParticipantForm(row, groups);
          return;
        }
        if (button.classList.contains("office-participant-groups")) {
          const groups = await json(participantURL(id) + "/groups");
          showModal("Группы участника", groups.length
            ? `<div class="office-table-wrap"><table class="office-table office-participant-groups-table">
                <thead><tr><th>Поток</th><th>Группа</th><th>Заметка</th></tr></thead>
                <tbody>${groups.map((group) => `<tr>
                  <td>${group.special ? "—" : "№" + esc(group.flow_number)}</td>
                  <td>${group.special ? esc(group.name) : "№" + esc(group.number)}</td>
                  <td>${group.special ? "—" : esc(group.note || "—")}</td>
                </tr>`).join("")}</tbody>
              </table></div>`
            : "<p>Участник пока не состоит в группах.</p>");
          return;
        }
        if (button.classList.contains("office-delete-participant")) {
          if (!window.confirm("Удалить участника?")) return;
          await json("/api/v1/owner/participants/" + encodeURIComponent(id), {
            method: "DELETE",
            headers: { "X-CSRF-Token": csrf },
          });
          loadClients();
          return;
        }
        if (button.classList.contains("office-edit-flow")) {
          const rows = await json("/api/v1/owner/flows");
          const row = rows.find((item) => item.id === id);
          editForm(
            "Редактирование потока",
            "/api/v1/owner/flows/" + encodeURIComponent(id),
            [
              { name: "name", label: "Заметка" },
              { name: "completed", label: "Поток завершён", type: "checkbox" },
            ],
            row,
            loadClients,
          );
          return;
        }
        if (button.classList.contains("office-edit-group")) {
          const rows = await json("/api/v1/owner/groups");
          const row = rows.find((item) => item.id === id);
          editForm(
            "Редактирование группы",
            "/api/v1/owner/groups/" + encodeURIComponent(id),
            [row.special ? { name: "name", label: "Название", required: true } : { name: "note", label: "Заметка" }],
            row,
            loadClients,
          );
          return;
        }
        if (button.classList.contains("office-service-archive")) {
          await json("/api/v1/owner/services/" + encodeURIComponent(id), {
            method: "DELETE",
            headers: { "X-CSRF-Token": csrf },
          });
          loadContent();
          return;
        }
        if (button.classList.contains("office-edit-service")) {
          const rows = await json("/api/v1/owner/services");
          const row = rows.find((item) => item.id === id);
          const [courses, reviews] = await Promise.all([
            json(
              "/api/v1/owner/services/" + encodeURIComponent(id) + "/courses",
            ),
            json(
              "/api/v1/owner/services/" + encodeURIComponent(id) + "/reviews",
            ),
          ]);
          showServiceForm(row, {
            course: courses.map((item) => item.id),
            review: reviews.map((item) => item.id),
          });
          return;
        }
        if (button.classList.contains("office-edit-review")) {
          const rows = await json("/api/v1/owner/reviews");
          const row = rows.find((item) => item.id === id);
          editForm(
            "Редактирование отзыва",
            "/api/v1/owner/reviews/" + encodeURIComponent(id),
            [
              { name: "author", label: "Автор", required: true },
              {
                name: "body",
                label: "Текст",
                type: "textarea",
                required: true,
              },
              { name: "source_url", label: "Источник" },
              {
                name: "visible",
                label: "Показывать на главной",
                type: "checkbox",
              },
            ],
            row,
            loadContent,
          );
          return;
        }
        if (button.classList.contains("office-delete-review")) {
          await json("/api/v1/owner/reviews/" + encodeURIComponent(id), {
            method: "DELETE",
            headers: { "X-CSRF-Token": csrf },
          });
          loadContent();
          return;
        }
        if (button.classList.contains("office-delete-category")) {
          if (!window.confirm("Удалить категорию?")) return;
          await json("/api/v1/owner/categories/" + encodeURIComponent(id), {
            method: "DELETE",
            headers: { "X-CSRF-Token": csrf },
          });
          loadRoles();
          return;
        }
        if (button.classList.contains("office-edit-category")) {
          const rows = await json("/api/v1/owner/categories");
          const row = rows.find((item) => item.id === id);
          editForm(
            "Редактирование категории",
            "/api/v1/owner/categories/" + encodeURIComponent(id),
            [
              { name: "name", label: "Название", required: true },
              {
                name: "makes_student",
                label: "Делает студентом",
                type: "checkbox",
              },
              {
                name: "requires_group",
                label: "Требует группу",
                type: "checkbox",
              },
              { name: "allow_repeat_purchase", label: "Разрешить повторную покупку", type: "checkbox" },
              { name: "requires_calendar", label: "Требует календарь", type: "checkbox" },
            ],
            row,
            loadRoles,
            { groupChecks: true },
          );
          return;
        }
        if (button.classList.contains("office-edit-class")) {
          const rows = await json("/api/v1/owner/classes");
          const row = rows.find((item) => item.id === id);
          editForm(
            "Редактирование класса",
            "/api/v1/owner/classes/" + encodeURIComponent(id),
            [
              { name: "name", label: "Название", required: true },
              { name: "symbol", label: "Обозначение" },
            ],
            row,
            loadRoles,
          );
          return;
        }
      } catch (error) {
        showError("Ошибка операции", error, "Не удалось выполнить операцию.");
        return;
      }
    }
    const row = event.target.closest("tr[data-id]");
    if (!row || event.target.closest("a,button,input")) return;
    try {
      if (subtab === "participants" && isOwner) {
        const purchases = await json(
          "/api/v1/owner/participants/" +
            encodeURIComponent(row.dataset.id) +
            "/purchases",
        );
        showModal(
          "Покупки участника",
          purchases.length
            ? '<div class="office-table-wrap"><table class="office-table"><thead><tr><th>Услуга</th><th>Цена</th><th>Статус</th><th>Дата</th></tr></thead><tbody>' +
                purchases
                  .map(
                    (purchase) =>
                      "<tr><td>" +
                      esc(purchase.service_title) +
                      "</td><td>" +
                      esc(purchase.service_price) +
                      " ₽</td><td>" +
                      esc(orderStatus(purchase)) +
                      "</td><td>" +
                      esc(formatOfficeDate(purchase.created_at)) +
                      "</td></tr>",
                  )
                  .join("") +
                "</tbody></table></div>"
            : "<p>Покупок пока нет.</p>",
        );
      } else if (subtab === "groups" || specialGroups) {
        const members = await json(
          "/api/v1/owner/groups/" +
            encodeURIComponent(row.dataset.id) +
            "/members",
        );
        showModal(
                specialGroups ? "Участники группы «" + row.dataset.title + "»" : "Участники группы №" + row.dataset.number,
          members.length
            ? '<table class="office-table"><tr><th>Имя</th><th>Email</th><th>Класс</th><th>Марафон</th></tr>' +
                members
                  .map(
                    (member) =>
                      "<tr><td>" +
                      personName(member) +
                      "</td><td>" +
                      esc(member.email) +
                      "</td><td>" +
                      participantClass(member) +
                      "</td><td>" +
                      marathonMark(member) +
                      "</td></tr>",
                  )
                  .join("") +
                "</table>"
            : "<p>Участников пока нет.</p>",
        );
      } else if (subtab === "flows") {
        const groups = await json("/api/v1/owner/groups");
        const filtered = groups.filter(
          (group) => group.flow_id === row.dataset.id,
        );
        showModal(
          "Группы потока №" + esc(row.dataset.number || row.number),
          '<div class="office-actions"><button class="btn" type="button" data-add-group-flow="' +
            esc(row.dataset.id) +
            '">Добавить группу</button></div>' +
            (filtered.length
            ? '<table class="office-table"><thead><tr><th>№</th><th>Заметка</th><th>Участники</th><th>Преподаватели</th><th>Чат</th><th>Календарь</th></tr></thead><tbody>' +
                filtered
                  .map(
                    (group) =>
                      '<tr data-modal-group-id="' +
                      esc(group.id) +
                      '" data-number="' +
                      esc(group.number) +
                      '" tabindex="0"><td>' +
                      esc(group.number) +
                      "</td><td>" +
                      esc(group.note || "—") +
                      "</td><td>" +
                      classCounts(group) +
                      "</td>" + groupTeacherCell(group) + groupChatCell(group) + groupCalendarCell(group) + "</tr>",
                  )
                  .join("") +
                "</tbody></table>"
            : "<p>Групп пока нет.</p>"),
        );
      }
    } catch (error) {
      showError("Ошибка загрузки", error, "Не удалось загрузить данные.");
    }
  });
  root.addEventListener("keydown", (event) => {
    if (
      (event.key === "Enter" || event.key === " ") &&
      event.target.matches("tr[data-id]")
    ) {
      event.preventDefault();
      event.target.click();
    }
  });
  const bindCreateForm = (form) => {
    if (!form || form.dataset.bound === "true") return;
    form.dataset.bound = "true";
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      const type = form.dataset.create;
      const endpoint =
        type === "specialGroup"
          ? "groups/special"
          : type === "flow"
          ? "flows"
          : type === "group"
            ? "groups"
            : type === "review"
              ? "reviews"
              : type === "course"
                ? "courses"
                : type === "category"
                  ? "categories"
                  : "classes";
      const data = Object.fromEntries(new FormData(form).entries());
      ["makes_student", "requires_group", "allow_repeat_purchase", "requires_calendar", "visible"].forEach((name) => {
        const field = form.elements[name];
        if (field) data[name] = field.checked;
      });
      try {
        await json("/api/v1/owner/" + endpoint, {
          method: "POST",
          headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf },
          body: JSON.stringify(data),
        });
        form.reset();
        if (modal && modal.open && form.closest("[data-modal-body]"))
          closeModal();
        if (root.dataset.activeTab === "clients") loadClients();
        if (root.dataset.activeTab === "content") loadContent();
        if (root.dataset.activeTab === "roles") loadRoles();
      } catch (error) {
        showError("Ошибка сохранения", error, "Не удалось сохранить запись.");
      }
    });
  };
  root.querySelectorAll("form[data-create]").forEach(bindCreateForm);
  const reviewCreateMarkup = () =>
    '<form class="office-form" data-create="review"><label>Автор<input name="author" required></label><label>Текст<textarea name="body" required></textarea></label><label>Ссылка на источник<input name="source_url"></label><label><input type="checkbox" name="visible" value="true"> Показывать на главной</label><div class="office-form-actions"><button class="btn" type="submit">Добавить отзыв</button><button class="btn" type="button" data-modal-close>Отмена</button></div></form>';
  const groupCreateMarkup = (flowID) =>
    '<form class="office-form" data-create="group"><input type="hidden" name="flow_id" value="' +
    esc(flowID) +
    '"><label>Заметка<input name="name" placeholder="Необязательно"></label><div class="office-form-actions"><button class="btn" type="submit">Добавить группу</button><button class="btn" type="button" data-modal-close>Отмена</button></div></form>';
  root.querySelector("[data-open-special-group-create]")?.addEventListener("click", () => {
    showModal("Добавить специальную группу", `
      <form class="office-form" data-create="specialGroup">
        <label>Название<input name="name" required maxlength="255"></label>
        <div class="office-form-actions">
          <button class="btn" type="submit">Добавить группу</button>
          <button class="btn" type="button" data-modal-close>Отмена</button>
        </div>
      </form>`);
    bindCreateForm(modalBody.querySelector('form[data-create="specialGroup"]'));
  });
  root.querySelectorAll("[data-open-flow-create]").forEach((button) =>
    button.addEventListener("click", async () => {
      try {
        await json("/api/v1/owner/flows", {
          method: "POST",
          headers: { "Content-Type": "application/json", "X-CSRF-Token": csrf },
          body: "{}",
        });
        loadClients();
      } catch (error) {
        showError("Ошибка создания потока", error, "Не удалось создать поток.");
      }
    }),
  );
  root.querySelectorAll("[data-open-participant-create]").forEach((button) =>
    button.addEventListener("click", async () => {
      try {
        await showParticipantForm();
      } catch (error) {
        showError("Ошибка загрузки", error, "Не удалось открыть форму участника.");
      }
    }),
  );
  root.querySelectorAll("[data-open-service-create]").forEach((button) =>
    button.addEventListener("click", () => showServiceForm()),
  );
  root.querySelectorAll("[data-open-review-create]").forEach((button) =>
    button.addEventListener("click", () => {
      showModal("Добавить отзыв", reviewCreateMarkup());
      bindCreateForm(modalBody.querySelector('form[data-create="review"]'));
    }),
  );
  root.querySelectorAll("[data-sync-moodle]").forEach((button) =>
    button.addEventListener("click", async () => {
      button.disabled = true;
      try {
        await json("/api/v1/owner/courses/sync", {
          method: "POST",
          headers: { "X-CSRF-Token": csrf },
        });
        loadContent();
      } catch (error) {
        showError(
          "Ошибка синхронизации",
          error,
          "Не удалось получить курсы Moodle. Повторите попытку позже.",
        );
      } finally {
        button.disabled = false;
      }
    }),
  );
  root.querySelectorAll("[data-assign-newcomers]").forEach((form) =>
    form.addEventListener("submit", async (event) => {
      event.preventDefault();
      const groupID = new FormData(form).get("group_id");
      const selected = Array.from(
        root.querySelectorAll("[data-newcomer]:checked"),
      ).map((input) => input.dataset.newcomer);
      try {
        for (const userID of selected)
          await json(
            "/api/v1/owner/groups/" + encodeURIComponent(groupID) + "/members",
            {
              method: "POST",
              headers: {
                "Content-Type": "application/json",
                "X-CSRF-Token": csrf,
              },
              body: JSON.stringify({ user_id: userID, queue: distributionQueue }),
            },
          );
        loadClients();
      } catch (error) {
        showError(
          "Ошибка назначения",
          error,
          "Не удалось назначить участника.",
        );
      }
    }),
  );
})();

(async () => {
  const esc = (value) =>
    String(value ?? "").replace(
      /[&<>"']/g,
      (char) =>
        ({
          "&": "&amp;",
          "<": "&lt;",
          ">": "&gt;",
          '"': "&quot;",
          "'": "&#39;",
        })[char],
    );
  const groupsBody = document.querySelector(
    '[data-table="participant-groups"]',
  );
  const purchasesBody = document.querySelector(
    '[data-table="participant-purchases"]',
  );
  try {
    const response = await fetch("/api/v1/groups");
    if (!response.ok) throw new Error("groups");
    const rows = await response.json();
    if (groupsBody)
      groupsBody.innerHTML = rows.length
        ? rows
            .map(
              (row) =>
                "<tr><td>" +
                esc(row.flow_id ? ("Группа №" + row.number + (row.name ? " · " + row.name : "")) : row.name) +
                "</td><td>" +
                esc(row.flow_id ? row.flow_number : "—") +
                "</td><td>" +
                (row.chat_url
                  ? '<a href="' +
                    esc(row.chat_url) +
                    '" target="_blank" rel="noopener noreferrer">Открыть чат</a>'
                  : (["pending", "creating", "link_pending", "linking"].includes(row.chat_state) ? "Создаётся…" : "—")) +
                "</td></tr>",
            )
            .join("")
        : '<tr><td colspan="3">Группы пока не назначены</td></tr>';
  } catch (_) {
    if (groupsBody)
      groupsBody.innerHTML =
        '<tr><td colspan="3">Не удалось загрузить группы</td></tr>';
  }
  if (purchasesBody) {
    try {
      const response = await fetch("/api/v1/purchases");
      if (!response.ok) throw new Error("purchases");
      const rows = await response.json();
      purchasesBody.innerHTML = rows.length
        ? rows
            .map(
              (row) =>
                "<tr><td>" +
                esc(row.service_title) +
                "</td><td>" +
                      esc(
                        {
                          SUCCESS: "Оплачен",
                          PAID: "Оплачен",
                          PENDING: "Ожидает оплаты",
                          CANCELED: "Отменён",
                          CANCELLED: "Отменён",
                          FAILED: "Ошибка оплаты",
                        }[String(row.status || "").toUpperCase()] || row.status || "—",
                      ) +
                "</td><td>" +
                esc(formatOfficeDate(row.created_at)) +
                "</td></tr>",
            )
            .join("")
        : '<tr><td colspan="3">Покупок пока нет</td></tr>';
    } catch (_) {
      purchasesBody.innerHTML =
        '<tr><td colspan="3">Не удалось загрузить покупки</td></tr>';
    }
  }
})();
