(() => {
  const params = new URLSearchParams(window.location.search);
  const key = params.get("error");
  const messages = {
    invalid_email: ["Ошибка входа", "Укажите корректный email."],
    invalid_credentials: ["Ошибка входа", "Неверный email или пароль."],
    unavailable: [
      "Ошибка входа",
      "Сервис временно недоступен. Повторите попытку позже.",
    ],
    session: ["Ошибка входа", "Не удалось создать сессию. Повторите попытку."],
  };
  const message = messages[key];
  const dialog = document.querySelector("[data-auth-dialog]");
  if (!dialog || !message) return;
  dialog.querySelector("[data-auth-title]").textContent = message[0];
  dialog.querySelector("[data-auth-message]").textContent = message[1];
  dialog.showModal();
  dialog
    .querySelector("[data-auth-close]")
    .addEventListener("click", () => dialog.close());
})();
