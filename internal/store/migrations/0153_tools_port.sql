-- ADR-0260: webmail, phpMyAdmin and Adminer answer on port 2096. A saved firewall that lets the web in lets that port in too.
UPDATE settings SET value = json_insert(value, '$.ports[#]', json('{"port":"2096","proto":"tcp","comment":"Webmail, phpMyAdmin, Adminer"}'))
WHERE key = 'firewall'
  AND EXISTS (SELECT 1 FROM json_each(settings.value, '$.ports') p WHERE json_extract(p.value, '$.port') = '443')
  AND NOT EXISTS (SELECT 1 FROM json_each(settings.value, '$.ports') p WHERE json_extract(p.value, '$.port') = '2096');
