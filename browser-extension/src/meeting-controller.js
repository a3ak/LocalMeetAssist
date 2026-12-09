(() => {
  const ns = globalThis.LMA;
  const point = entry => entry && ({ id: entry.id, url: entry.url, glob: entry.glob });
  const PAGE_CHANGE_DELAY_MS = 3000;
  const pageKey = value => {
    try {
      const url = new URL(value);
      return url.origin + url.pathname.replace(/\/+$/, '');
    } catch {
      return String(value || '').split('#')[0].split('?')[0].replace(/\/+$/, '');
    }
  };
  const matchesGlob = (glob, url) => {
    try { return !!glob && ns.compilePatterns([glob])[0].test(url); } catch { return false; }
  };
  const validPage = (url, glob) => {
    try { return ['http:', 'https:'].includes(new URL(url).protocol) && !ns.isControlUrl(url) && matchesGlob(glob, url); } catch { return false; }
  };
  ns.MeetingController = class {
    constructor(tracker, now) { this.tracker = tracker; this.now = now; this.data = { active: null, revision: null }; this.rows = []; }
    async init() {
      const saved = (await this.tracker.api.sessionGet('meetingControl')).meetingControl;
      this.hasSession = saved?.version === 1 && (saved.active === null || typeof saved.active === 'boolean');
      if (this.hasSession) {
        this.data = saved;
        // Older workers used linked as permanent permission to navigate anywhere.
        if (this.data.controller) delete this.data.controller.linked;
        if (this.data.switchAt && this.data.switchArmed === undefined) this.data.switchArmed = !this.data.restartWaiting;
      }
      const local = (await this.tracker.api.storageGet('recordingRecovery')).recordingRecovery;
      this.recoveryPending = !this.hasSession || saved.recoveryPending === true;
      this.recovery = local;
      this.localSignature = JSON.stringify(local || null);
    }
    clearControl() {
      for (const key of ['origin','controller','candidate','stopAt','switchAt','switchArmed','switchStarted','switchSequence','lostAt','closedAt','stopRequested','notice','restartWaiting']) delete this.data[key];
    }
    async reset() {
      this.clearControl(); this.data = { active: null, revision: null }; this.recoveryPending = false;
      this.recovery = null; await this.persist();
    }
    async persist() {
      await this.tracker.persist(); await this.tracker.api.sessionSet({ meetingControl: { ...this.data, version: 1, recoveryPending: this.recoveryPending } });
      if (this.recoveryPending) return; // Do not discard the restart context before the first authoritative state.
      const d = this.data;
      const local = d.active && d.owned && d.origin && this.clientId ? {
        schema_version: 1, client_id: this.clientId, source_url: d.origin.url,
        source_glob: d.origin.glob, recording_revision: d.revision,
        controller_url: d.controller?.url || d.origin.url, controller_glob: d.controller?.glob || d.origin.glob,
        ...(d.switchArmed && d.switchAt ? { switch_at: d.switchAt, switch_started: d.switchStarted } : {})
      } : null;
      const signature = JSON.stringify(local);
      if (signature === this.localSignature) return;
      if (local) await this.tracker.api.storageSet({ recordingRecovery: local });
      else await this.tracker.api.storageRemove('recordingRecovery');
      this.localSignature = signature;
    }
    recording(active, revision, owner, scenario = 'recording', allowBind = true) {
      const d = this.data;
      const owned = owner && scenario === 'recording';
      const changedSession = d.active === true && revision !== d.revision;
      const ended = d.active === true && (!active || changedSession);
      if (ended) {
        // Only a confirmed stop may expose the replacement as a new meeting.
        if (d.pageChange) this.tracker.invalidate(d.pageChange.id);
        else this.tracker.invalidate();
        this.clearControl();
      }
      if (d.origin && !owned) { this.tracker.invalidate(); this.clearControl(); }
      const r = this.recovery;
      let recovered = false;
      if (this.recoveryPending && r) {
        recovered = active && owned && r.schema_version === 1 && r.client_id === this.clientId
          && Number.isSafeInteger(r.recording_revision) && r.recording_revision === revision
          && typeof r.source_url === 'string' && r.source_url.length > 0 && r.source_url.length <= 4096
          && typeof r.source_glob === 'string' && r.source_glob.length > 0 && r.source_glob.length <= 4096
          && validPage(r.source_url, r.source_glob)
          && (r.controller_url === undefined || (typeof r.controller_url === 'string' && r.controller_url.length <= 4096
            && typeof r.controller_glob === 'string' && r.controller_glob.length <= 4096 && validPage(r.controller_url, r.controller_glob)));
        // A rejected recovery context must never be repurposed as a new source for a running recording.
        allowBind = false;
      }
      if (recovered) {
        this.tracker.invalidate();
        d.origin = { url: r.source_url, glob: r.source_glob };
        d.controller = { url: r.controller_url || r.source_url, glob: r.controller_glob || r.source_glob };
        d.active = true; d.owned = true; this.startSwitch(false); d.restartWaiting = true;
        if (Number.isFinite(r.switch_at) && Number.isFinite(r.switch_started)) {
          d.switchAt = r.switch_at; d.switchStarted = r.switch_started; d.switchArmed = true;
        }
        d.notice = 'Браузер перезапущен. Ожидание управляющей страницы.';
      } else if (active && d.active !== true && d.candidate && owned && allowBind) {
        d.origin = { ...d.candidate }; d.controller = { ...d.candidate };
        this.tracker.invalidate(d.controller.id);
        delete d.candidate;
      }
      this.recoveryPending = false; this.recovery = null;
      d.active = active; d.revision = revision; d.owned = owned;
      if (ended || (r && (!active || r.recording_revision !== revision))) d.needsEmpty = true;
      if (active && owned && !d.origin) d.notice = 'Локальный контекст встречи отсутствует. Запись можно завершить кнопкой Stop.';
    }
    decline() {
      this.tracker.invalidate(null, 'Отклонена');
      delete this.data.candidate;
    }
    changePage(page, at = this.now()) {
      const d = this.data;
      if (!d.pageChange || d.pageChange.id !== page.id || pageKey(d.pageChange.url) !== pageKey(page.url)) {
        d.pageChange = { ...point(page), at };
      } else {
        // Query/hash changes must not postpone switching to another room.
        d.pageChange.url = page.url; d.pageChange.glob = page.glob;
      }
      d.notice = 'Страница встречи изменилась. Текущая запись завершится, затем начнётся новая.';
    }
    observe(event) {
      const d = this.data, controller = d.controller;
      if (!event || !controller) return;
      // Presence is decided from the complete tab snapshot, never this tab id alone.
      if (event.id === controller.id && (event.kind === 'removed'
        || (event.kind === 'navigation' && pageKey(event.url) !== pageKey(controller.url)))) {
        d.closedAt = Number.isFinite(event.at) ? event.at : this.now();
      }
    }
    startSwitch(armed = true) {
      const d = this.data;
      if (!d.active || !d.owned || !d.origin) throw new Error('Запись не привязана к странице встречи.');
      if (d.stopRequested) throw new Error('Завершение записи уже запрошено.');
      d.switchStarted = this.now(); d.switchSequence = this.tracker.sequence; d.switchAt = this.now() + 60000; d.switchArmed = armed;
      delete d.stopAt;
      d.notice = armed ? 'Следующая новая страница встречи продолжит текущую запись.' : 'Ожидание управляющей страницы.';
    }
    bind(page, notice) {
      const d = this.data;
      d.controller = point(page);
      this.tracker.invalidate(page.id);
      for (const key of ['switchAt','switchArmed','switchStarted','switchSequence','stopAt','lostAt','closedAt','restartWaiting','pageChange']) delete d[key];
      d.notice = notice;
    }
    select(tab) {
      const d = this.data;
      if (!d.active || !d.owned || !d.origin) throw new Error('Запись не привязана к странице встречи.');
      if (d.stopRequested) throw new Error('Завершение записи уже запрошено.');
      if (!Number.isSafeInteger(tab?.id)) throw new Error('Активная вкладка недоступна.');
      const glob = tab.glob || this.patterns?.find(pattern => matchesGlob(pattern, tab.url));
      if (!validPage(tab.url, glob)) throw new Error('Активная страница не соответствует GLOB встречи.');
      this.bind({ ...tab, glob }, 'Управление передано. Исходный URL встречи сохранён.');
    }
    collect(tabs, config, expressions, settings) {
      this.patterns = config.patterns;
      const base = this.tracker.collect(tabs, expressions, settings, config.enabled);
      const now = this.now(), d = this.data;
      const rows = tabs.flatMap(tab => {
        if (ns.isControlUrl(tab.url)) return [];
        const index = expressions.findIndex(re => re.test(tab.url || ''));
        if (index < 0) return [];
        return [{ ...this.tracker.entries.get(tab.id), title: tab.title || '', glob: config.patterns[index] }];
      });
      let urls = [], stopDue = false, deadline = base.nextDeadline;
      const choose = rows.filter(row => row.admitted).sort((a,b) => a.enteredAt-b.enteredAt || a.id-b.id);
      if (d.active && d.owned && d.origin && config.enabled) {
        const targetKey = pageKey(d.controller?.url || d.origin.url);
        const present = tabs.find(tab => tab.id === d.controller?.id && pageKey(tab.url) === targetKey)
          || tabs.find(tab => pageKey(tab.url) === targetKey);
        // Canonical page presence includes duplicates, even pre-opened/stale tabs.
        // Activation is irrelevant; neither query nor hash changes leave a room.
        if (present && !d.stopRequested) {
          if (d.lostAt !== undefined || d.restartWaiting) d.notice = 'Запись продолжена: повторно открыта та же комната встречи.';
          if (d.controller) d.controller.id = present.id;
          for (const key of ['lostAt','closedAt','stopAt','pageChange','restartWaiting']) delete d[key];
          if (d.switchAt && !d.switchArmed) delete d.switchAt;
        }
        const armed = d.switchArmed && d.switchAt !== undefined;
        const transfer = !d.stopRequested && armed && now <= d.switchAt && choose.find(row => pageKey(row.url) !== targetKey
          && row.enteredAt >= d.switchStarted && row.enteredAt <= d.switchAt
          && (row.sequence || 0) > d.switchSequence && now - row.enteredAt <= settings.maxAgeSeconds * 1000);
        if (transfer) {
          this.bind(transfer, 'Запись продолжена: управление передано новой странице встречи.');
        } else if (!present) {
          if (d.lostAt === undefined) d.lostAt = d.closedAt ?? now;
          if (!d.switchAt && d.stopAt === undefined) d.stopAt = d.lostAt + settings.stopDelaySeconds * 1000;
          // Fresh matching pages are eligible across all configured GLOBs. Old
          // pre-opened pages were invalidated when the controller was bound.
          const fresh = rows.filter(row => row.enteredAt !== null && now - row.enteredAt <= settings.maxAgeSeconds * 1000
            && pageKey(row.url) !== targetKey);
          const replacement = fresh.find(row => row.id === d.pageChange?.id && pageKey(row.url) === pageKey(d.pageChange.url))
            || fresh.find(row => row.id === d.controller?.id) || fresh.sort((a,b) => a.enteredAt-b.enteredAt || a.id-b.id)[0];
          if (replacement) this.changePage(replacement, replacement.enteredAt);
          else if (d.pageChange) { delete d.pageChange; d.notice = ''; }
          if (d.pageChange && !d.switchAt) {
            const due = d.pageChange.at + PAGE_CHANGE_DELAY_MS;
            if (now >= due && !d.stopRequested) { d.stopAt = Math.min(d.stopAt ?? now, now); stopDue = true; }
            if (now < due) deadline = deadline === null ? due : Math.min(deadline, due);
          }
        }
        if (d.switchAt !== undefined && now >= d.switchAt) {
          const expiredAt = d.switchAt;
          for (const key of ['switchAt','switchArmed','switchStarted','switchSequence','restartWaiting']) delete d[key];
          d.notice = 'Ожидание переключения истекло.';
          if (!present && !transfer) d.stopAt = expiredAt + settings.stopDelaySeconds * 1000;
        }
        if (d.stopAt !== undefined && now >= d.stopAt && !present && !transfer) stopDue = true;
        urls = [d.origin.url]; // History source is immutable, even after rebind.
        for (const at of [d.switchAt,d.stopAt]) if (at !== undefined && at > now) deadline = deadline === null ? at : Math.min(deadline,at);
      } else if (!d.active && config.enabled) {
        if (d.pageChange && !tabs.some(tab => tab.id === d.pageChange.id && pageKey(tab.url) === pageKey(d.pageChange.url))) delete d.pageChange;
        let candidate = null;
        if (d.pageChange) {
          candidate = choose.find(row => row.id === d.pageChange.id && pageKey(row.url) === pageKey(d.pageChange.url)) || null;
          if (candidate) delete d.pageChange;
        } else {
          candidate = choose.find(row => row.id === d.candidate?.id && row.url === d.candidate.url) || choose[0];
        }
        d.candidate = point(candidate);
        if (candidate) urls = [candidate.url];
      }
      const freshRows = rows.map(row => ({ ...row, ...this.tracker.entries.get(row.id) }));
      this.rows = freshRows;
      return { ...base, urls, stopDue, nextDeadline: deadline, rows: freshRows };
    }
  };
})();
