(action, request, replyText) => {
  const root = document.querySelector('wujie-app[data-wujie-id="interaction"]')?.shadowRoot || document;
  const list = root.querySelector('.private-msg-list');
  const tabs = list?.querySelectorAll('.private-msg-list-header .weui-desktop-tab__nav') || [];
  const tab = Array.from(tabs).find(item => item.textContent.trim() === '打招呼消息');
  if (!tab) return {state: 'missing'};
  if (action === 'probe') return {state: 'ready'};
  if (!tab.classList.contains('weui-desktop-tab__nav_current')) {
    if (action === 'select') tab.querySelector('a')?.click();
    return {state: 'inactive'};
  }

  const rows = Array.from(list.querySelectorAll('.private-msg-wrapper .session-wrap'));
  if (action === 'select') {
    const row = rows.find(item => item.querySelector('.avatar .dot'));
    if (!row) {
      // 翻到列表底部，由页面按需加载后续会话。
      const container = list.querySelector('.session-container');
      if (container) container.scrollTop = container.scrollHeight;
      return {state: 'idle'};
    }
    const token = String(request);
    const name = row.querySelector('.feed-title .name')?.textContent.trim();
    if (!name) return {state: 'idle'};
    row.dataset.greetingReplyToken = token;
    row.click();
    return {state: 'selected', name};
  }

  // 点击会清除红点。通过原会话节点和选中状态核对收件人，同名会话也要分别处理。
  const active = rows.find(row => row.classList.contains('active-session'));
  if (!active) return {state: 'waiting'};
  if (active.dataset.greetingReplyToken !== String(request)) return {state: 'changed'};
  const dialog = list.closest('.body-wrap')?.querySelector('.session-dialog');
  const header = dialog?.querySelector('.header h2.left span');
  const name = active.querySelector('.feed-title .name')?.textContent.trim();
  if (!header || (header.textContent.trim() || '微信用户') !== name) return {state: 'waiting'};
  const history = dialog.querySelector('.session-content-wrapper');
  if (!history?.querySelector('.content-left')) return {state: 'waiting'};
  const outgoing = history.querySelector('.content-right');
  if (action === 'confirm') {
    if (!outgoing) return {state: 'waiting'};
    if (outgoing.querySelector('.fail-icon')) return {state: 'failed'};
    // 新消息先在界面上乐观显示，收到平台成功状态或服务端消息编号后再记为已发送。
    const record = outgoing.closest('.text-wrapper')?.__vue__;
    if (record?.record?.message?.textMsg?.content === replyText &&
        (record.record.message.svrMsgId ||
         (record.MsgSendStatus && record.currentMsgStatus === record.MsgSendStatus.Success))) {
      return {state: 'sent'};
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
