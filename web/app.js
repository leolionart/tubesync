'use strict';

document.addEventListener('alpine:init', () => {
  const relative = new Intl.RelativeTimeFormat('vi', { numeric: 'auto' });

  Alpine.data('app', () => ({
    state: { skipSimilar: true, playlists: [], active: [], recent: [], errors: [], counts: {}, aside: {}, job: {}, concurrency: 1 },
    offline: false,
    busy: false,
    loading: '', // 'preview', 'import', 'tracks' or 'delete' while waiting
    draft: { url: '', codec: 'opus', interval: 1440 },
    list: { playlist: {}, tracks: [], q: '', status: '' },
    edit: { name: '', options: {} },
    aside: { group: 'skipped', q: '', tracks: [] },
    pick: { track: {}, q: '', list: [] },
    doomed: { id: 0, name: '', files: false },
    report: { sources: [], applied: false },
    cookies: '',
    intervals: [
      { value: 0, label: 'Chỉ khi bấm' }, { value: 60, label: 'Mỗi giờ' }, { value: 180, label: 'Mỗi 3 giờ' },
      { value: 360, label: 'Mỗi 6 giờ' }, { value: 720, label: 'Mỗi 12 giờ' }, { value: 1440, label: 'Mỗi ngày' },
      { value: 4320, label: 'Mỗi 3 ngày' }, { value: 10080, label: 'Mỗi tuần' },
    ],
    asideGroups: [
      { key: 'skipped', label: 'Bỏ qua' }, { key: 'duplicate', label: 'Trùng' }, { key: 'missing', label: 'Thiếu file' },
      { key: 'filtered', label: 'Bị lọc' }, { key: 'unavailable', label: 'Mất trên YouTube' },
      { key: 'removed', label: 'Đã bỏ khỏi playlist' },
    ],
    flags: [
      { key: 'download', label: 'Tự tải bài mới' }, { key: 'embedMetadata', label: 'Nhúng tag' },
      { key: 'embedCover', label: 'Nhúng cover' }, { key: 'saveCover', label: 'Lưu ảnh .jpg' },
      { key: 'folderArt', label: 'Cover thư mục' }, { key: 'writeNfo', label: 'Ghi file .nfo' },
      { key: 'writeJson', label: 'Ghi .info.json' },
    ],
    statusText: {
      pending: 'chờ', downloading: 'đang tải', done: 'đã tải', failed: 'lỗi',
      skipped: 'bỏ qua', filtered: 'bị lọc', unavailable: 'đã mất', duplicate: 'trùng',
    },
    statusClass: {
      downloading: 'bg-primary-container text-on-primary-container',
      failed: 'bg-error-container text-on-error-container',
    },

    init() {
      const events = new EventSource('api/events');
      events.onmessage = (event) => {
        this.state = JSON.parse(event.data);
        this.offline = false;
      };
      events.onerror = () => { this.offline = true; };
    },

    say(text, error = false) {
      window.notify(text, error ? 8000 : 3500);
    },

    // returns the reply, or null after showing what went wrong
    async call(method, path, body) {
      try {
        const response = await fetch(path, {
          method,
          body: typeof body === 'string' || body === undefined ? body : JSON.stringify(body),
        });
        const data = await response.json();
        if (!response.ok) throw new Error(data.error);
        return data;
      } catch (error) {
        this.say(error.message || 'Không kết nối được', true);
        return null;
      }
    },

    async addPlaylist() {
      const { url, codec, interval } = this.draft;
      if (!url.trim() || this.busy) return;
      this.busy = true;
      if (await this.call('POST', 'api/playlists', { url, options: { ...this.defaults(), codec, interval } })) {
        this.draft.url = '';
        this.say('Đã thêm, đang quét playlist');
      }
      this.busy = false;
    },
    defaults() {
      return {
        download: true, embedMetadata: true, embedCover: true, saveCover: true, folderArt: true, sponsorBlock: 'all',
      };
    },
    async sync(id) { if (await this.call('POST', `api/playlists/${id}/sync`)) this.say('Đã yêu cầu đồng bộ'); },
    async syncAll() { if (await this.call('POST', 'api/sync')) this.say('Đang đồng bộ tất cả playlist'); },
    async setPaused(paused) { await this.call('PUT', 'api/settings', { paused }); },
    async setConcurrency(value) { await this.call('PUT', 'api/settings', { concurrency: Number(value) }); },
    async setSkipSimilar(skipSimilar) { await this.call('PUT', 'api/settings', { skipSimilar }); },
    async setDeleteRemoved(deleteRemoved) { await this.call('PUT', 'api/settings', { deleteRemoved }); },
    async retry(id) { if (await this.call('POST', `api/tracks/${id}/retry`)) this.reload('Đã đưa vào hàng đợi'); },
    async skip(id) { if (await this.call('POST', `api/tracks/${id}/skip`)) this.reload('Đã bỏ qua'); },
    async retryAll() {
      const result = await this.call('POST', 'api/playlists/0/retry');
      if (result) this.say(`Thử lại ${result.queued} bài`);
    },
    async repair(id) {
      if (await this.call('POST', `api/playlists/${id}/repair`)) this.say('Đang bổ sung cover và metadata');
      this.$refs.tracks.hide();
    },
    reload(text) {
      this.say(text);
      if (this.$refs.tracks.open) this.loadTracks();
    },

    openTracks(playlist) {
      this.list = { playlist, tracks: [], q: '', status: '' };
      this.$refs.tracks.show();
      this.loadTracks();
    },
    async loadTracks() {
      const query = new URLSearchParams({ q: this.list.q, status: this.list.status });
      this.loading = 'tracks';
      this.list.tracks = (await this.call('GET', `api/playlists/${this.list.playlist.id}/tracks?${query}`)) || [];
      this.loading = '';
    },

    // songs which are not downloaded unless asked for, of every playlist
    asideTotal() { return this.asideGroups.reduce((sum, g) => sum + (this.state.aside[g.key] || 0), 0); },
    openAside(group) {
      this.aside = { group, q: '', tracks: [] };
      this.$refs.aside.show();
      this.loadAside();
    },
    async loadAside() {
      const { group } = this.aside;
      this.loading = 'aside';
      const tracks = (await this.call('GET', `api/aside?group=${group}`)) || [];
      this.loading = '';
      if (group === this.aside.group) this.aside.tracks = tracks;
    },
    asideMatches() {
      const q = this.aside.q.trim().toLowerCase();
      return this.aside.tracks.filter((t) => !q || `${t.title} ${t.uploader} ${t.playlist} ${t.videoId}`.toLowerCase().includes(q));
    },
    async retryAside(ids) {
      if (!ids.length || this.loading) return;
      this.loading = 'aside';
      const result = await this.call('POST', 'api/tracks/retry', { ids });
      this.loading = '';
      if (result) this.say(`Đã đưa ${result.queued} bài vào hàng đợi${result.refused ? `. Còn lại: ${result.refused}` : ''}`, !!result.refused);
      await this.loadAside();
    },

    async deleteAside(ids) {
      if (!ids.length || this.loading) return;
      this.loading = 'aside';
      const result = await this.call('POST', 'api/tracks/delete', { ids });
      this.loading = '';
      if (result) this.say(`Đã chuyển ${result.deleted} bài vào thùng rác`);
      await this.loadAside();
    },

    // another upload of a song whose video is dead
    findOther(track) {
      this.pick = { track, q: '', list: [] };
      this.$refs.pick.show();
      if (track.title) this.searchOther();
    },
    async searchOther() {
      if (this.loading) return;
      const { track, q } = this.pick;
      this.loading = 'pick';
      const found = await this.call('GET', `api/tracks/${track.id}/alternatives?q=${encodeURIComponent(q)}`);
      this.loading = '';
      if (found && this.pick.track.id === track.id) Object.assign(this.pick, { q: found.query, list: found.list || [] });
    },
    async useOther(videoId) {
      if (!(await this.call('POST', `api/tracks/${this.pick.track.id}/replace`, { videoId }))) return;
      this.$refs.pick.hide();
      this.say('Đã đưa bản thay thế vào hàng đợi');
      this.loadAside();
    },
    clock: (seconds) => `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, '0')}`,
    watch: (id) => `https://www.youtube.com/watch?v=${encodeURIComponent(id)}`,

    editPlaylist(p) {
      this.edit = JSON.parse(JSON.stringify(p));
      this.$refs.edit.show();
    },
    async savePlaylist() {
      if (await this.call('PUT', `api/playlists/${this.edit.id}`, { options: this.edit.options })) {
        this.$refs.edit.hide();
        this.say('Đã lưu');
      }
    },
    askDelete(p) {
      this.doomed = { id: p.id, name: p.name, files: false };
      this.$refs.remove.show();
    },
    async deletePlaylist() {
      const { id, files } = this.doomed;
      if (this.loading) return;
      this.loading = 'delete';
      if (await this.call('DELETE', `api/playlists/${id}${files ? '?files=1' : ''}`)) this.say('Đã xoá');
      this.loading = '';
      this.$refs.remove.hide();
    },

    // a large library takes a while: the dialog opens at once and shows it
    async previewImport() {
      if (this.loading) return;
      this.loading = 'preview';
      this.report = { sources: [], applied: false };
      this.$refs.import.show();
      const report = await this.call('GET', 'api/import');
      this.loading = '';
      if (report) this.report = report;
      else this.$refs.import.hide();
    },
    async applyImport() {
      if (this.loading) return;
      this.loading = 'import';
      const report = await this.call('POST', 'api/import');
      this.loading = '';
      if (report) this.report = report;
    },

    async saveCookies() {
      if (await this.call('PUT', 'api/cookies', this.cookies)) {
        this.cookies = '';
        this.say('Đã lưu cookies');
      }
    },
    async deleteCookies() { if (await this.call('DELETE', 'api/cookies')) this.say('Đã xoá cookies'); },

    total(p) {
      return Object.values(p.counts).reduce((sum, n) => sum + n, 0);
    },
    thumb: (id) => `https://i.ytimg.com/vi/${encodeURIComponent(id)}/mqdefault.jpg`,
    syncText(p) {
      if (p.scanning) return 'Đang quét playlist…';
      if (p.queued) return 'Đang chờ quét';
      const interval = this.intervals.find((i) => i.value === p.options.interval);
      const every = interval ? interval.label : `Mỗi ${p.options.interval} phút`;
      return `${every} · quét lần cuối ${p.lastSync ? this.ago(p.lastSync) : 'chưa bao giờ'}`;
    },
    ago(unix) {
      const seconds = unix - Date.now() / 1000;
      for (const [unit, size] of [['day', 86400], ['hour', 3600], ['minute', 60]]) {
        if (Math.abs(seconds) >= size) return relative.format(Math.round(seconds / size), unit);
      }
      return relative.format(Math.round(seconds), 'second');
    },
    bytes(value) {
      if (!value) return '?';
      const units = ['B', 'KB', 'MB', 'GB'];
      let unit = 0;
      while (value >= 1024 && unit < units.length - 1) {
        value /= 1024;
        unit += 1;
      }
      return `${value.toFixed(unit ? 1 : 0)} ${units[unit]}`;
    },
    describe(p) {
      if (p.stage === 'searching') return 'Video gốc không còn, đang tìm bản thay thế…';
      if (p.stage === 'processing') return `Đang xử lý (${p.step})…`;
      if (p.stage !== 'downloading') return 'Đang chuẩn bị…';
      return [
        `${Math.round(p.percent)}%`,
        `${this.bytes(p.done)} / ${this.bytes(p.total)}`,
        p.speed ? `${this.bytes(p.speed)}/s` : '',
        p.eta ? `còn ${Math.round(p.eta)} giây` : '',
      ].filter(Boolean).join(' · ');
    },
  }));
});
