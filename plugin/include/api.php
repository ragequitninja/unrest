<?php
// nginx has checked the session, and the webGui the token of every POST, before this runs.
// Only POST is checked, so no other method may write.

const SOCKET = '/var/run/@NAME@/api.sock';
// For what a browser would show as a page, such as a container's SVG icon opened by itself.
const NO_SCRIPT = "default-src 'none'; style-src 'unsafe-inline'; sandbox";

function problem(int $status, string $slug, string $title, string $detail): never {
  http_response_code($status);
  header('Content-Type: application/problem+json');
  exit(json_encode([
    'type'   => "problem:$slug",
    'title'  => $title,
    'status' => $status,
    'detail' => $detail,
  ]));
}

function text(array $from, string $key): string {
  return is_string($from[$key] ?? null) ? $from[$key] : '';
}

$write = $_SERVER['REQUEST_METHOD'] === 'POST';
if (!$write && $_SERVER['REQUEST_METHOD'] !== 'GET') {
  header('Allow: GET, POST');
  problem(405, 'method-not-allowed', 'Method Not Allowed', 'Send a GET, or a POST that names the method.');
}

$from   = $write ? $_POST : $_GET;
$method = $write ? text($from, 'method') : 'GET';
$path   = text($from, 'path');
$query  = text($from, 'query');
$body   = $write ? text($from, 'body') : '';

if (!in_array($method, ['GET', 'POST', 'PUT', 'PATCH', 'DELETE'], true)) {
  problem(400, 'invalid-request', 'Bad Request', 'That method is not carried.');
}
if (!preg_match('~\A/v1/(?:[A-Za-z0-9/_.\~:@+,-]|%[0-9A-Fa-f]{2})+\z~', $path)
    || preg_match('~[\x00-\x1f\x7f]|(?:^|/)\.\.?(?:/|$)~', rawurldecode($path))) {
  problem(400, 'invalid-request', 'Bad Request', 'That path is not carried.');
}
if (!preg_match('~\A[!"$-\~]*\z~', $query)) {
  problem(400, 'invalid-request', 'Bad Request', 'The query is not encoded.');
}

$headers = ['Expect:', 'Accept: */*'];
if ($write) $headers[] = 'X-Token-Checked: 1';
if ($body !== '') $headers[] = 'Content-Type: application/json';

set_time_limit(0);
ignore_user_abort(true); // PHP ending the script inside curl's callback would leave the socket open
while (ob_get_level()) ob_end_clean();
ini_set('default_mimetype', '');

$answered = false;
$kept = [];
$curl = curl_init('http://localhost'.$path.($query === '' ? '' : "?$query"));
curl_setopt_array($curl, [
  CURLOPT_UNIX_SOCKET_PATH => SOCKET,
  CURLOPT_PROXY            => '', // the webGui puts the owner's proxy in the environment
  CURLOPT_PATH_AS_IS       => true,
  CURLOPT_CONNECTTIMEOUT   => 5,
  CURLOPT_CUSTOMREQUEST    => $method,
  CURLOPT_HTTPHEADER       => $headers,
  CURLOPT_HEADERFUNCTION   => function ($curl, string $line) use (&$answered, &$kept): int {
    if (preg_match('~^(Content-Type|Content-Disposition|Content-Length|Content-Security-Policy):\s*(.*?)\s*$~i', $line, $m)) {
      $kept[strtolower($m[1])] = $m[2];
    } elseif (trim($line) === '') {
      http_response_code(curl_getinfo($curl, CURLINFO_RESPONSE_CODE));
      $json = preg_match('~^application/(?:problem\+)?json(?:;|$)~i', $kept['content-type'] ?? '');
      $download = preg_match('~^attachment(?:;|$)~i', $kept['content-disposition'] ?? '');
      foreach ($kept as $name => $value) header("$name: $value");
      // A browser holds an answer to every policy it has, so the daemon's can only add to this one.
      if (!$json && !$download) header('Content-Security-Policy: '.NO_SCRIPT, false);
      header('Cache-Control: no-store');
      header('X-Content-Type-Options: nosniff');
      header('X-Accel-Buffering: no'); // nginx would spool a download to a file in RAM
      $answered = true;
      flush();
    }
    return strlen($line);
  },
  CURLOPT_WRITEFUNCTION    => function ($curl, string $data): int {
    echo $data;
    flush();
    return connection_aborted() ? 0 : strlen($data);
  },
]);
if ($body !== '') curl_setopt($curl, CURLOPT_POSTFIELDS, $body);

if (curl_exec($curl) === false) {
  if ($answered) exit; // nginx breaks the connection when less than Content-Length came
  if (curl_errno($curl) === CURLE_COULDNT_CONNECT) {
    problem(503, 'not-running', 'Service Unavailable', "The backup service isn't running.");
  }
  problem(502, 'interrupted', 'Bad Gateway', 'The backup service stopped before it answered.');
}
