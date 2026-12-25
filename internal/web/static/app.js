document.addEventListener("DOMContentLoaded", function () {
  var buttons = document.querySelectorAll(".copy-btn");
  buttons.forEach(function (btn) {
    btn.addEventListener("click", function () {
      var box = btn.closest(".curl-box");
      if (!box) return;
      var codeEl = box.querySelector(".curl-code");
      if (!codeEl || !navigator.clipboard) return;
      navigator.clipboard.writeText(codeEl.textContent || "").then(function () {
        var orig = btn.textContent;
        btn.textContent = "Copied";
        setTimeout(function () {
          btn.textContent = orig;
        }, 1200);
      });
    });
  });
});
