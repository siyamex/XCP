"use strict";
var $ = function (id) { return document.getElementById(id); };

function records() {
  var spf = ["v=spf1"];
  if ($("here").checked) spf.push("a", "mx");
  document.querySelectorAll("fieldset input[value]:not(#here):checked").forEach(function (x) { spf.push("include:" + x.value); });
  spf.push("~all");
  var dmarc = "v=DMARC1; p=" + $("policy").value;
  var to = $("reports").value.trim();
  if (/^[^\s@;,]+@[^\s@;,]+$/.test(to)) dmarc += "; rua=mailto:" + to;
  return [
    { what: "SPF: who may send your mail", name: "@", value: spf.join(" "), note: "A domain has one SPF record: edit the one you have instead of adding a second." },
    { what: "DMARC: what to do with the rest", name: "_dmarc", value: dmarc, note: "" }
  ];
}

function draw() {
  var out = $("out"), domain = $("domain").value.trim() || "your domain";
  out.textContent = "";
  records().forEach(function (r) {
    var box = document.createElement("section"), h = document.createElement("h2"), p = document.createElement("p"), code = document.createElement("textarea");
    h.textContent = r.what;
    p.textContent = "Type TXT, name " + r.name + ", in the DNS zone of " + domain + ". " + r.note;
    code.readOnly = true; code.rows = 2; code.value = r.value; code.setAttribute("aria-label", r.what);
    code.addEventListener("focus", function () { code.select(); });
    box.append(h, p, code);
    out.append(box);
  });
}
$("f").addEventListener("input", draw);
$("f").addEventListener("submit", function (e) { e.preventDefault(); });
draw();
