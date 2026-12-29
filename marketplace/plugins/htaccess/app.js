"use strict";
var $ = function (id) { return document.getElementById(id); };

function rules() {
  var out = [], rw = [];
  if ($("https").checked) rw.push("RewriteCond %{HTTPS} !=on", "RewriteCond %{HTTP:X-Forwarded-Proto} !=https", "RewriteRule ^ https://%{HTTP_HOST}%{REQUEST_URI} [R=301,L]");
  if ($("www").value === "strip") rw.push("RewriteCond %{HTTP_HOST} ^www\\.(.+)$ [NC]", "RewriteRule ^ %{REQUEST_SCHEME}://%1%{REQUEST_URI} [R=301,L]");
  if ($("www").value === "add") rw.push("RewriteCond %{HTTP_HOST} !^www\\. [NC]", "RewriteRule ^ %{REQUEST_SCHEME}://www.%{HTTP_HOST}%{REQUEST_URI} [R=301,L]");
  if ($("hide").checked) rw.push("RewriteRule (^|/)\\.(?!well-known(/|$)) - [F]", "RewriteRule \\.(sql|bak|old|log)$ - [F,NC]");
  if (rw.length) out.push("RewriteEngine On", rw.join("\n"), "");
  if ($("list").checked) out.push("Options -Indexes", "");
  var nf = $("notfound").value.trim();
  if (/^\/[\w./-]+$/.test(nf)) out.push("ErrorDocument 404 " + nf, "");
  if ($("cache").checked) out.push("<IfModule mod_headers.c>", "  <FilesMatch \"\\.(css|js|png|jpe?g|gif|webp|svg|woff2?)$\">", "    Header set Cache-Control \"public, max-age=2592000\"", "  </FilesMatch>", "</IfModule>", "");
  return out.join("\n");
}
function draw() { $("out").value = rules(); }
$("f").addEventListener("input", draw);
$("f").addEventListener("submit", function (e) { e.preventDefault(); });
$("out").addEventListener("focus", function () { $("out").select(); });
draw();
