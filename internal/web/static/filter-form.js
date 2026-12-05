// Filter form: mirrors the body into the block preview and inserts a function
// call at the cursor. With JS off the page still shows the block and the names.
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

  Array.prototype.forEach.call(form.querySelectorAll("[data-insert]"), function (button) {
    button.addEventListener("click", function () {
      var call = button.getAttribute("data-insert");
      if (!call) return;
      body.setRangeText(call, body.selectionStart, body.selectionEnd, "end");
      body.focus();
      render();
    });
  });
})();
