(function () {
  var form = document.querySelector("form[data-filter-form]");
  if (!form) return;
  var nameInput = form.querySelector("[name=name]");
  var body = form.querySelector("[name=body]");
  var preview = document.querySelector("[data-filter-preview]");
  if (!body || !preview) return;

  function block() {
    var name = nameInput && nameInput.value.trim()
      ? nameInput.value.trim()
      : preview.getAttribute("data-name") || "";
    var text = body.value.replace(/^\n+/, "").replace(/\s+$/, "");
    var head = "filter " + name + " {";
    return text ? head + "\n" + text + "\n}" : head + "\n}";
  }

  function render() {
    preview.textContent = block();
  }

  form.addEventListener("input", render);
  form.addEventListener("change", render);
})();
