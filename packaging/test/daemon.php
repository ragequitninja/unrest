<?php
// Stands in for the daemon while the shim is tested: says what it was sent, and misbehaves on request.
$socket = $argv[1];
@unlink($socket);
$server = stream_socket_server("unix://$socket", $errno, $error);
while (true) {
  $client = @stream_socket_accept($server, -1);
  if (!$client) continue;
  $head = '';
  while (!str_ends_with($head, "\r\n\r\n") && ($line = fgets($client)) !== false) $head .= $line;
  $length = preg_match('/^Content-Length: (\d+)/mi', $head, $m) ? (int)$m[1] : 0;
  $body = $length ? stream_get_contents($client, $length) : '';
  [$method, $target] = explode(' ', $head);
  $say = fn(string $more, string $text = '') => fwrite($client, "HTTP/1.1 $more\r\nConnection: close\r\n\r\n$text");
  switch (strtok($target, '?')) {
    case '/v1/none':
      $say('204 No Content');
      break;
    case '/v1/refused':
      $say("409 Conflict\r\nContent-Type: application/problem+json\r\nContent-Length: 14", '{"status":409}');
      break;
    case '/v1/icon':
      $say("200 OK\r\nContent-Type: image/svg+xml", '<svg xmlns="http://www.w3.org/2000/svg"/>');
      break;
    case '/v1/icon-own':
      $say("200 OK\r\nContent-Type: image/svg+xml\r\nContent-Security-Policy: default-src 'self'", '<svg xmlns="http://www.w3.org/2000/svg"/>');
      break;
    case '/v1/inline':
      $say("200 OK\r\nContent-Type: text/html\r\nContent-Disposition: inline; filename=attachment.html", '<script>1</script>');
      break;
    case '/v1/untyped':
      $say('200 OK', '<script>1</script>');
      break;
    case '/v1/big':
      $say("200 OK\r\nContent-Type: application/octet-stream\r\nContent-Disposition: attachment; filename*=UTF-8''big%20file.bin\r\nContent-Length: ".(2 << 30));
      $block = str_repeat('0123456789abcdef', 65536);
      for ($i = 0; $i < 2048; $i++) if (@fwrite($client, $block) === false) { file_put_contents('/tmp/gone', $i); break; }
      break;
    case '/v1/cut':
      $say("200 OK\r\nContent-Type: application/zip\r\nContent-Length: 1000", 'PK');
      usleep(300000);
      break;
    case '/v1/slow':
      $say("200 OK\r\nContent-Type: text/plain\r\nTransfer-Encoding: chunked", "6\r\nfirst\n\r\n");
      sleep(3);
      fwrite($client, "5\r\nlast\n\r\n0\r\n\r\n");
      break;
    case '/v1/silent':
      break;
    default:
      $text = json_encode(['method' => $method, 'target' => $target, 'head' => $head, 'body' => $body], JSON_UNESCAPED_SLASHES);
      $say("200 OK\r\nContent-Type: application/json\r\nX-Inside: 1\r\nContent-Length: ".strlen($text), $text);
  }
  fclose($client);
}
