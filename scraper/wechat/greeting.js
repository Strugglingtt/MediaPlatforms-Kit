(action, request, replyText, knownKeysJSON, privateCursor) => {
  const root = document.querySelector('wujie-app[data-wujie-id="interaction"]')?.shadowRoot || document;
  const list = root.querySelector('.private-msg-list');
  const tabs = list?.querySelectorAll('.private-msg-list-header .weui-desktop-tab__nav') || [];
  const mode = action.startsWith('private_') ? 'private' : 'greeting';
  const tabName = mode === 'private' ? '私信' : '打招呼消息';
  const tab = Array.from(tabs).find(item => item.textContent.trim() === tabName);
  if (!tab) return {state: 'missing'};
  if (action === 'probe') return {state: 'ready'};
  if (!tab.classList.contains('weui-desktop-tab__nav_current')) {
    if (action.endsWith('_select')) tab.querySelector('a')?.click();
    return {state: 'inactive'};
  }

  const rows = Array.from(list.querySelectorAll('.private-msg-wrapper .session-wrap'));
  const sessionKey = row => {
    const name = row.querySelector('.feed-title .name')?.textContent.trim();
    const avatar = row.querySelector('.avatar img, .avatar .feed-img')?.getAttribute('src') || '';
    const sessionId = row.dataset.sessionId || row.getAttribute('data-id') || '';
    return name ? JSON.stringify([name, avatar, sessionId]) : '';
  };
  if (action.endsWith('_select')) {
    const greetedKeys = new Set(JSON.parse(knownKeysJSON || '[]'));
    const row = mode === 'greeting'
      ? rows.find(item => !greetedKeys.has(sessionKey(item)))
      : (() => {
          const unread = rows.filter(item => item.querySelector('.avatar .dot'));
          const candidates = unread.length ? unread : rows;
          const cursor = Math.max(0, Number(privateCursor) || 0);
          return candidates[cursor % candidates.length];
        })();
    if (!row) {
      const container = list.querySelector('.session-container');
      if (container) container.scrollTop = container.scrollHeight;
      return {state: 'idle'};
    }
    const token = String(request);
    const name = row.querySelector('.feed-title .name')?.textContent.trim();
    const key = sessionKey(row);
    if (!name || !key) return {state: 'idle'};
    row.dataset.greetingReplyToken = token;
    row.click();
    return {state: 'selected', name, key};
  }

  const active = rows.find(row => row.classList.contains('active-session'));
  if (!active) return {state: 'waiting'};
  if (active.dataset.greetingReplyToken !== String(request)) return {state: 'changed'};
  const dialog = list.closest('.body-wrap')?.querySelector('.session-dialog');
  const header = dialog?.querySelector('.header h2.left span');
  const name = active.querySelector('.feed-title .name')?.textContent.trim();
  if (!header || (header.textContent.trim() || '微信用户') !== name) return {state: 'waiting'};
  const history = dialog.querySelector('.session-content-wrapper');
  if (!history?.querySelector('.content-left')) return {state: 'waiting'};

  if (action === 'private_capture') {
    const incoming = Array.from(history.querySelectorAll('.content-left'));
    const rawLastText = incoming.at(-1)?.textContent.trim() || '';
    const lastText = name && rawLastText.endsWith(name)
      ? rawLastText.slice(0, -name.length).trim()
      : rawLastText;
    const signature = JSON.stringify(incoming.map(item => item.textContent.trim()));
    return {state: 'observed', name, lastText, incomingSignature: signature};
  }

  const outgoing = history.querySelector('.content-right');
  if (action === 'greeting_confirm') {
    if (!outgoing) return {state: 'waiting'};
    if (outgoing.querySelector('.fail-icon')) return {state: 'failed'};
    const record = outgoing.closest('.text-wrapper')?.__vue__;
    if (record?.record?.message?.textMsg?.content === replyText &&
        (record.record.message.svrMsgId ||
         (record.MsgSendStatus && record.currentMsgStatus === record.MsgSendStatus.Success))) {
      const incoming = Array.from(history.querySelectorAll('.content-left'));
      const incomingSignature = JSON.stringify(incoming.map(item => item.textContent.trim()));
      return {state: 'sent', incomingSignature};
    }
    return {state: 'waiting'};
  }
  if (outgoing) return {state: 'replied'};
  const editor = dialog.querySelector('.footer textarea.edit_area');
  const button = dialog.querySelector('.footer .btn button, .footer button.btn');
  if (!editor || !button || button.textContent.trim() !== '发送' || button.disabled ||
      editor.disabled || !button.getClientRects().length) return {state: 'waiting'};
  if (editor.value.trim()) return {state: 'draft'};
  editor.value = replyText;
  editor.dispatchEvent(new Event('input', {bubbles: true}));
  button.click();
  return {state: 'submitted'};
}
