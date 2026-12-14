// Посредник «Дима Крохобор» (Cloudflare Worker).
// 1) Принимает отчёты из программы и кладёт их в закрытую группу автора. Ключ бота живёт только здесь.
// 2) Видит, когда автор отвечает (Reply) на сообщение с отчётом, и запоминает ответ.
// 3) Отдаёт ответ программе, которая знает секретный ключ своего отчёта.
//
// Что нужно задать в Cloudflare (подробно — в relay/ИНСТРУКЦИЯ.md):
//   KV-хранилище с именем привязки KV
//   секреты: BOT_TOKEN (ключ бота), REPORT_CHAT (номер группы), HOOK_SECRET (длинная случайная строка)

const DAY = 86400;
const KEEP = 90 * DAY;            // сколько хранить отчёт и ответы
const MAX_FILE = 2 * 1024 * 1024; // отчёт — это текст, больше 2 МБ не берём
const HOUR_LIMIT = 6;             // отчётов с одного адреса в час
const MAX_ITEMS = 30;             // сколько отчётов можно проверить за один запрос
const MAX_REPLY = 3500;           // обрезаем слишком длинный ответ

const json = (o, status = 200) =>
  new Response(JSON.stringify(o), { status, headers: { 'content-type': 'application/json; charset=utf-8' } });

async function sha256(s) {
  const b = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(s));
  return [...new Uint8Array(b)].map(x => x.toString(16).padStart(2, '0')).join('');
}

function same(a, b) { // сравнение без подсказок по времени
  if (a.length !== b.length) return false;
  let r = 0;
  for (let i = 0; i < a.length; i++) r |= a.charCodeAt(i) ^ b.charCodeAt(i);
  return r === 0;
}

// распаковка с потолком размера (защита от «бомбы»)
async function gunzip(bytes, max) {
  const reader = new Blob([bytes]).stream().pipeThrough(new DecompressionStream('gzip')).getReader();
  const parts = []; let total = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    total += value.length;
    if (total > max) throw new Error('too big');
    parts.push(value);
  }
  const out = new Uint8Array(total); let o = 0;
  for (const p of parts) { out.set(p, o); o += p.length; }
  return out;
}

const validSecret = s => typeof s === 'string' && /^[0-9a-f]{32,128}$/.test(s);
const validNo = s => typeof s === 'string' && /^\d{5,8}$/.test(s);

async function handleReport(request, env) {
  const ip = request.headers.get('cf-connecting-ip') || 'x';
  const rlKey = 'rl:' + await sha256(ip);
  const used = parseInt(await env.KV.get(rlKey) || '0', 10);
  if (used >= HOUR_LIMIT) return json({ ok: false, error: 'Слишком много отчётов подряд. Попробуй через час.' }, 429);

  let form;
  try { form = await request.formData(); } catch { return json({ ok: false, error: 'Не разобрал отчёт' }, 400); }
  const secret = form.get('secret');
  const file = form.get('file');
  if (!validSecret(secret) || !file || typeof file === 'string') return json({ ok: false, error: 'Отчёт неполный' }, 400);
  if (file.size > MAX_FILE) return json({ ok: false, error: 'Отчёт слишком большой' }, 413);
  let bytes = new Uint8Array(await file.arrayBuffer());
  if (form.get('gz') === '1') { // программа сжимает отчёт, чтобы он проходил даже через «16 КБ»
    try { bytes = await gunzip(bytes, MAX_FILE); } catch { return json({ ok: false, error: 'Не смог распаковать отчёт' }, 400); }
  }
  const version = String(form.get('version') || '').slice(0, 20);
  const osName = String(form.get('os') || '').slice(0, 30);

  // свободный номер из пяти цифр
  let no = '';
  for (let i = 0; i < 20; i++) {
    const n = String(10000 + Math.floor(Math.random() * 90000));
    if (!(await env.KV.get('rep:' + n))) { no = n; break; }
  }
  if (!no) return json({ ok: false, error: 'Не нашёл свободный номер, попробуй ещё раз' }, 503);

  const out = new FormData();
  out.append('chat_id', env.REPORT_CHAT);
  out.append('caption', `Отчёт №${no}\nДима Крохобор ${version} · ${osName}`);
  out.append('document', new File([bytes], `report-${no}.txt`, { type: 'text/plain' }));
  let tg;
  try {
    const r = await fetch(`https://api.telegram.org/bot${env.BOT_TOKEN}/sendDocument`, { method: 'POST', body: out });
    tg = await r.json();
  } catch { return json({ ok: false, error: 'Не получилось передать отчёт в Telegram' }, 502); }
  if (!tg || !tg.ok) return json({ ok: false, error: 'Telegram не принял отчёт' }, 502);

  const msgId = tg.result.message_id;
  await env.KV.put('rep:' + no, JSON.stringify({ h: await sha256(secret), msg: msgId, replies: [] }), { expirationTtl: KEEP });
  await env.KV.put('msg:' + msgId, no, { expirationTtl: KEEP });
  await env.KV.put(rlKey, String(used + 1), { expirationTtl: 3600 });
  return json({ ok: true, no });
}

// Telegram присылает сюда каждое сообщение в группе. Нас интересуют только ответы (Reply) на отчёты.
async function handleHook(request, env) {
  if (!same(request.headers.get('x-telegram-bot-api-secret-token') || '', env.HOOK_SECRET || '')) {
    return new Response('no', { status: 403 });
  }
  let up;
  try { up = await request.json(); } catch { return new Response('ok'); }
  const m = up && up.message;
  if (!m || !m.reply_to_message || String(m.chat && m.chat.id) !== String(env.REPORT_CHAT)) return new Response('ok');
  const text = (m.text || m.caption || '').trim();
  if (!text) return new Response('ok');

  // ответ мог быть и на сообщение-ответ: ищем отчёт по цепочке
  let no = await env.KV.get('msg:' + m.reply_to_message.message_id);
  if (!no) return new Response('ok');
  const raw = await env.KV.get('rep:' + no);
  if (!raw) return new Response('ok');
  const rep = JSON.parse(raw);
  if (!rep.replies.some(r => r.id === m.message_id)) {
    rep.replies.push({ id: m.message_id, text: text.slice(0, MAX_REPLY), ts: (m.date || Math.floor(Date.now() / 1000)) });
    rep.replies = rep.replies.slice(-20);
    await env.KV.put('rep:' + no, JSON.stringify(rep), { expirationTtl: KEEP });
  }
  // ответ на ответ тоже считается этим же отчётом
  await env.KV.put('msg:' + m.message_id, no, { expirationTtl: KEEP });
  return new Response('ok');
}

async function handleReplies(request, env) {
  let body;
  try { body = await request.json(); } catch { return json({ ok: false }, 400); }
  const items = Array.isArray(body.items) ? body.items.slice(0, MAX_ITEMS) : [];
  const replies = [];
  for (const it of items) {
    if (!it || !validNo(it.no) || !validSecret(it.secret)) continue;
    const raw = await env.KV.get('rep:' + it.no);
    if (!raw) continue;
    const rep = JSON.parse(raw);
    if (!same(rep.h, await sha256(it.secret))) continue; // чужой номер без ключа ничего не получит
    const after = Number.isFinite(it.after) ? it.after : 0;
    for (const r of rep.replies) if (r.id > after) replies.push({ no: it.no, id: r.id, text: r.text, ts: r.ts });
  }
  return json({ ok: true, replies });
}

// Один раз открыть /setup?key=<HOOK_SECRET> — и бот начнёт присылать сюда ответы из группы.
async function handleSetup(url, env) {
  if (!same(url.searchParams.get('key') || '', env.HOOK_SECRET || '')) return new Response('no', { status: 403 });
  const r = await fetch(`https://api.telegram.org/bot${env.BOT_TOKEN}/setWebhook`, {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ url: `${url.origin}/hook`, secret_token: env.HOOK_SECRET, allowed_updates: ['message'] }),
  });
  const t = await r.json();
  return new Response(t.ok ? 'Готово: бот подключён к посреднику.' : 'Не получилось: ' + (t.description || 'неизвестная ошибка'),
    { status: t.ok ? 200 : 500, headers: { 'content-type': 'text/plain; charset=utf-8' } });
}

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    try {
      if (request.method === 'POST' && url.pathname === '/report') return await handleReport(request, env);
      if (request.method === 'POST' && url.pathname === '/hook') return await handleHook(request, env);
      if (request.method === 'POST' && url.pathname === '/replies') return await handleReplies(request, env);
      if (request.method === 'GET' && url.pathname === '/setup') return await handleSetup(url, env);
      if (url.pathname === '/') return new Response('Дима Крохобор: посредник работает.', { headers: { 'content-type': 'text/plain; charset=utf-8' } });
    } catch (e) {
      return json({ ok: false, error: 'Сбой посредника' }, 500);
    }
    return new Response('not found', { status: 404 });
  },
};
