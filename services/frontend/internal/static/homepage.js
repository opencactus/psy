(() => {
  const accountLink = document.querySelector("[data-account-link]");
  const modal = document.getElementById("modal");
  const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)");
  let modalOpener;
  let accountRequest;

  const categoryTabs = document.querySelector("[data-public-category-tabs]");
  if (categoryTabs) {
    const buttons = Array.from(categoryTabs.querySelectorAll('[role="tab"]'));
    const panelFor = (button) => document.getElementById(button.getAttribute("aria-controls"));
    const selectTab = (selected) => {
      if (selected.getAttribute("aria-selected") === "true") return;
      for (const button of buttons) {
        const active = button === selected;
        button.setAttribute("aria-selected", String(active));
        button.tabIndex = active ? 0 : -1;
        const panel = panelFor(button);
        panel.getAnimations?.().forEach((animation) => animation.cancel());
        panel.hidden = !active;
      }
      if (!reducedMotion.matches) {
        panelFor(selected).animate?.(
          [{ opacity: 0, transform: "translateY(5px)" }, { opacity: 1, transform: "translateY(0)" }],
          { duration: 230, easing: "ease-out" },
        );
      }
    };
    categoryTabs.addEventListener("click", (event) => {
      const button = event.target.closest('[role="tab"]');
      if (button) selectTab(button);
    });
    categoryTabs.addEventListener("keydown", (event) => {
      const index = buttons.indexOf(event.target);
      if (index < 0) return;
      const navigation = {
        ArrowRight: (index + 1) % buttons.length,
        ArrowLeft: (index - 1 + buttons.length) % buttons.length,
        Home: 0,
        End: buttons.length - 1,
      };
      if (!Object.hasOwn(navigation, event.key)) return;
      event.preventDefault();
      const next = buttons[navigation[event.key]];
      selectTab(next);
      next.focus();
    });
  }

  const currentAccount = () => {
    if (!accountRequest) {
      accountRequest = fetch("/api/v1/me", {
        credentials: "same-origin",
        cache: "no-store",
      }).then((response) => {
        if (response.status === 401) return null;
        if (!response.ok) throw new Error("Account unavailable");
        return response.json();
      });
    }
    return accountRequest;
  };

  const updateAccountLink = async () => {
    if (!accountLink) return;
    try {
      const user = await currentAccount();
      if (!user) return;
      accountLink.textContent =
        [user.name, user.surname].filter(Boolean).join(" ") ||
        user.email ||
        "Личный кабинет";
      accountLink.href = "/office/";
    } catch {
      // Keep the login link available if the account service cannot be reached.
    }
  };

  const setModalOpen = (open) => {
    modal.classList.toggle("active", open);
    document.body.classList.toggle("modal-open", open);
    if (open) {
      modal.focus({ preventScroll: true });
      return;
    }
    if (modalOpener) window.htmx?.trigger(modalOpener, "htmx:abort");
    modal.replaceChildren();
    modal.setAttribute("aria-labelledby", "modal-title");
    modalOpener?.focus({ preventScroll: true });
    modalOpener = undefined;
  };

  const showPayment = (open) => {
    const description = document.getElementById("modal-description");
    const payment = document.getElementById("modal-payment");
    if (!description || !payment) return;

    const update = () => {
      description.classList.toggle("hidden", open);
      payment.classList.toggle("hidden", !open);
      modal.querySelector(".modal-content")?.classList.toggle("modal-payment-open", open);
      const title = open ? "payment-title" : "modal-title";
      modal.setAttribute("aria-labelledby", title);
      document.getElementById(title)?.focus({ preventScroll: true });
    };

    if (document.startViewTransition && !reducedMotion.matches) {
      document.startViewTransition(update);
    } else {
      update();
    }
    if (open) updatePaymentAccountState();
  };

  const updatePaymentAccountState = async () => {
    const form = document.getElementById("payment-form");
    const accountRequired = document.getElementById("payment-account-required");
    const status = document.getElementById("payment-status");
    if (!form || !accountRequired || !status) return;
    status.textContent = "Проверяем вход…";
    try {
      const user = await currentAccount();
      form.classList.toggle("hidden", !user);
      accountRequired.classList.toggle("hidden", Boolean(user));
      status.textContent = "";
    } catch {
      accountRequest = undefined;
      status.textContent = "Не удалось проверить вход. Повторите попытку.";
    }
  };

  const showRequestError = (event) => {
    const source = event.detail.elt;
    const status = event.detail.xhr?.status;
    if (source?.id === "payment-form") {
      if (status === 401) {
        accountRequest = Promise.resolve(null);
        updatePaymentAccountState();
        return;
      }
      const message = document.getElementById("payment-status");
      if (!message) return;
      message.textContent = status === 422
        ? "Вы уже приобрели эту услугу. Повторная покупка отключена."
        : status === 409
        ? "Обновите страницу и попробуйте снова."
        : "Не удалось перейти к оплате. Повторите попытку.";
    }
    if (source === modalOpener && modal.classList.contains("active")) {
      const panel = document.createElement("div");
      panel.className = "glass-block modal-content modal-payment-open";
      const message = document.createElement("h2");
      message.id = "modal-title";
      message.tabIndex = -1;
      message.textContent = "Не удалось открыть описание";
      const closeButton = document.createElement("button");
      closeButton.type = "button";
      closeButton.className = "close-btn";
      closeButton.textContent = "×";
      closeButton.setAttribute("aria-label", "Закрыть");
      closeButton.dataset.closeModal = "";
      panel.append(closeButton, message);
      modal.replaceChildren(panel);
      message.focus({ preventScroll: true });
    }
  };

  document.addEventListener("click", (event) => {
    const target = event.target;
    if (!(target instanceof Element)) return;
    const scrollButton = target.closest("[data-scroll-to]");
    if (scrollButton) {
      document.getElementById(scrollButton.dataset.scrollTo)?.scrollIntoView({
        behavior: reducedMotion.matches ? "auto" : "smooth",
      });
      return;
    }
    const openButton = target.closest("[data-open-modal]");
    if (openButton) {
      modalOpener = openButton;
      setModalOpen(true);
      return;
    }
    if (target.closest("[data-close-modal]") || target === modal) {
      setModalOpen(false);
      return;
    }
    if (target.closest("[data-show-payment]")) showPayment(true);
    if (target.closest("[data-show-description]")) showPayment(false);
  });

  document.addEventListener("keydown", (event) => {
    if (!modal.classList.contains("active")) return;
    if (event.key === "Escape") {
      setModalOpen(false);
    }
    if (event.key !== "Tab") return;

    const controls = [...modal.querySelectorAll("button:not([disabled]), a[href]")]
      .filter((element) => element.getClientRects().length > 0);
    const edge = event.shiftKey ? controls[0] : controls.at(-1);
    if (controls.length === 0 || !controls.includes(document.activeElement) ||
        document.activeElement === edge) {
      event.preventDefault();
      const next = event.shiftKey ? controls.at(-1) : controls[0];
      next?.focus();
    }
  });

  document.addEventListener("htmx:afterSettle", (event) => {
    if (!modal.classList.contains("active") || !modal.contains(event.detail.target)) return;
    document.getElementById("modal-title")?.focus({ preventScroll: true });
  });
  document.addEventListener("htmx:responseError", showRequestError);
  document.addEventListener("htmx:sendError", showRequestError);

  if (modal.classList.contains("active")) setModalOpen(true);
  updateAccountLink();
})();
