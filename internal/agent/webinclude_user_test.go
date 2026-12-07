package agent

import (
	"strings"
	"testing"
)

func TestCheckUserIncludeAccepts(t *testing.T) {
	for name, s := range map[string]string{
		"empty":         "",
		"comments":      "# nothing here\n\n   # more",
		"headers":       "Header set X-Frame-Options \"SAMEORIGIN\"\nHeader always set Strict-Transport-Security \"max-age=31536000\"\nHeader unset X-Powered-By\nHeader append Cache-Control public",
		"expires":       "ExpiresActive On\nExpiresByType image/png \"access plus 1 month\"\nExpiresDefault \"access plus 2 days\"",
		"types":         "AddType application/wasm .wasm\nAddType text/x-custom .foo .bar\nAddCharset UTF-8 .html\nAddEncoding gzip .gz\nAddLanguage en-GB .en\nAddDefaultCharset utf-8\nForceType application/octet-stream",
		"index":         "DirectoryIndex index.html index.php home.htm",
		"errors":        "ErrorDocument 404 /errors/404.html\nErrorDocument 500 \"Something broke\"\nErrorDocument 503 https://status.example.com/",
		"redirects":     "Redirect 301 /old /new\nRedirect /a https://example.org/b\nRedirectPermanent /x /y\nRedirectMatch 301 ^/blog/(.*)$ https://blog.example.com/$1\nRedirectTemp /t /u",
		"deflate":       "AddOutputFilterByType DEFLATE text/html text/css application/javascript",
		"require":       "<Location \"/admin\">\n    Require ip 203.0.113.0/24 198.51.100.7\n</Location>\n<Files \"secret.txt\">\n    Require all denied\n</Files>",
		"sections":      "<IfModule mod_headers.c>\n    Header set X-Test 1\n</IfModule>\n<FilesMatch " + `"\.(jpg|png)$"` + ">\n    Header set Cache-Control \"max-age=86400\"\n</FilesMatch>",
		"limits":        "LimitRequestBody 10485760\nOptions -Indexes +MultiViews\nFileETag MTime Size",
		"windows lines": "Header set X-A 1\r\nHeader set X-B 2\r\n",
		"not ip":        "<Location /private>\n  Require not ip 192.0.2.5\n</Location>",
	} {
		if err := CheckUserInclude(s); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCheckUserIncludeRefuses(t *testing.T) {
	for name, s := range map[string]string{
		"include a file":     "Include /etc/passwd",
		"include optional":   "IncludeOptional /home/other/*.conf",
		"load a module":      "LoadModule evil_module /tmp/evil.so",
		"set a handler":      "SetHandler server-status",
		"add a handler":      "AddHandler cgi-script .pl",
		"alias to files":     "Alias /x /etc",
		"script alias":       "ScriptAlias /cgi /home/other/cgi",
		"rewrite":            "RewriteEngine On\nRewriteRule ^ /etc/passwd",
		"rewrite alone":      "RewriteRule ^a$ b [P]",
		"proxy":              "ProxyPass / http://127.0.0.1:3306/",
		"php settings":       "php_admin_value open_basedir /",
		"env":                "SetEnv SECRET x",
		"env from file":      "Header set X \"expr=%{file:/etc/passwd}\"",
		"file function":      "Header set X \"%{file('/etc/passwd')}\"",
		"variable":           "Header set X ${APACHE_RUN_USER}",
		"options exec":       "Options +ExecCGI",
		"options symlinks":   "Options +FollowSymLinks",
		"options includes":   "Options +Includes",
		"directory section":  "<Directory /home>\nRequire all granted\n</Directory>",
		"virtualhost":        "<VirtualHost *:80>\n</VirtualHost>",
		"if section":         "<If \"file('/etc/passwd') =~ /x/\">\nHeader set A b\n</If>",
		"unclosed":           "<Location /a>\nHeader set A b",
		"closer only":        "</Location>",
		"wrong closer":       "<Location /a>\n</Files>",
		"deep":               "<Location /a>\n<Location /b>\n<Location /c>\n<Location /d>\n<Location /e>\nHeader set A b\n</Location>\n</Location>\n</Location>\n</Location>\n</Location>",
		"continued line":     "Header set A " + string(rune(92)) + "\nb",
		"control":            "Header set A b\x00",
		"unclosed quote":     "Header set A \"b",
		"header action":      "Header setifempty A b",
		"header name":        "Header set A:B c",
		"header expression":  "Header set A b expr=%{HTTP_HOST}=='x'",
		"bad error code":     "ErrorDocument 200 /ok",
		"error to a file":    "ErrorDocument 404 relative/file.html",
		"redirect elsewhere": "Redirect /a file:///etc/passwd",
		"redirect js":        "Redirect /a javascript:alert(1)",
		"redirect status":    "Redirect 200 /a /b",
		"deflate other":      "AddOutputFilterByType INCLUDES text/html",
		"require expr":       "Require expr %{HTTP_HOST} == 'x'",
		"require user":       "Require valid-user",
		"require local":      "Require local",
		"limit too big":      "LimitRequestBody 99999999999",
		"bad mime":           "AddType not-a-type .x",
		"bad extension":      "AddType text/plain .a/b",
		"auth":               "AuthType Basic",
		"files with quote":   "<Files \"a\"b\">\n</Files>",
		"section arg":        "<Location /a b>\n</Location>",
		"too long":           "Header set A b\n" + strings.Repeat("# padding\n", MaxUserInclude/10+10),
		"invalid utf8":       "Header set A \xff\xfe",
	} {
		if err := CheckUserInclude(s); err == nil {
			t.Errorf("%s: accepted:\n%s", name, s)
		}
	}
}

func TestCheckUserIncludeNamesTheLine(t *testing.T) {
	err := CheckUserInclude("Header set A b\n\nSetHandler x")
	if err == nil || !strings.Contains(err.Error(), "line 3") || !strings.Contains(err.Error(), "SetHandler") {
		t.Errorf("%v", err)
	}
}
