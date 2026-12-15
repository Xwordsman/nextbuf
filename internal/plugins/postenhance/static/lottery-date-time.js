const minute = 60_000;
const hour = 60 * minute;
const day = 24 * hour;
const pad = number => String(number).padStart(2, '0');
const dateText = date => new Date(date).toISOString().slice(0, 10);
const timeText = value => `${pad(Math.floor(value / 60))}:${pad(value % 60)}`;
const dayStart = value => Math.floor(value / day) * day;
const mondayOffset = value => (new Date(value).getUTCDay() + 6) % 7;

function monthStart(value, step = 0) {
  const date = new Date(value);
  return Date.UTC(date.getUTCFullYear(), date.getUTCMonth() + step, 1);
}

function numberButton(label) {
  const button = document.createElement('button');
  button.type = 'button';
  button.textContent = label;
  return button;
}

export function initializeLotteryDateTime(field, watchPickerPosition) {
  const find = selector => field.querySelector(selector);
  const input = find('#lottery-draw-at');
  const calendar = find('.lottery-draw-calendar');
  const clock = find('.lottery-draw-clock');
  const dateTrigger = find('[data-draw-trigger="date"]');
  const timeTrigger = find('[data-draw-trigger="time"]');
  const dateClear = find('[data-draw-clear="date"]');
  const timeClear = find('[data-draw-clear="time"]');
  const days = find('[data-draw-days]');
  const dateShortcuts = [...calendar.querySelectorAll('[data-draw-day]')];
  const [previousMonth, nextMonth] = calendar.querySelectorAll('[data-draw-month]');
  const timeShortcuts = [...clock.querySelectorAll('[data-draw-time]')];
  const confirm = find('[data-draw-confirm]');
  const formatter = new Intl.DateTimeFormat('en-GB', {
    timeZone: field.dataset.zone, calendar: 'gregory', numberingSystem: 'latn', hourCycle: 'h23',
    year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric',
  });

  // Use UTC for arithmetic on site-local calendar fields, independent of locale formatting.
  function wallTime(instant) {
    const parts = {};
    for (const { type, value } of formatter.formatToParts(instant)) {
      if (type !== 'literal') parts[type] = Number(value);
    }
    return Date.UTC(parts.year, parts.month - 1, parts.day, parts.hour, parts.minute);
  }

  // Keep the native datetime-local field if the browser cannot supply the site time.
  if (!formatter.formatToParts || !Number.isFinite(wallTime(Date.now()))) return;
  const initial = input.valueAsNumber;
  let selectedDay = Number.isFinite(initial) ? dayStart(initial) : null;
  let selectedTime = selectedDay === null ? null : Math.floor((initial - selectedDay) / minute);
  let earliest, latest, today, firstDay, lastDay, month;
  let pendingDay, pendingTime, available;

  function updateBounds() {
    const now = Date.now();
    earliest = Math.floor(now / minute) * minute + minute;
    latest = now + Number(field.dataset.days) * day;
    today = dayStart(wallTime(now));
    firstDay = dayStart(wallTime(earliest));
    lastDay = dayStart(wallTime(latest));
  }

  function timesOn(date) {
    // Sample both sides of the day to account for hours skipped or repeated during DST changes.
    const samples = [date - day, date, date + day, date + 2 * day];
    const offsets = [...new Set(samples.map(instant => wallTime(instant) - instant))];
    const result = new Set();
    for (let value = 0; value < 24 * 60; value++) {
      const wall = date + value * minute;
      if (offsets.some(offset => {
        const instant = wall - offset;
        return instant >= earliest && instant <= latest && (offsets.length === 1 || wallTime(instant) === wall);
      })) result.add(value);
    }
    return result;
  }

  function syncInputs() {
    const date = selectedDay === null ? '' : dateText(selectedDay);
    const time = selectedTime === null ? '' : timeText(selectedTime);
    const value = date && time ? `${date}T${time}` : '';
    dateTrigger.lastElementChild.textContent = date || '选择日期';
    timeTrigger.lastElementChild.textContent = time || '选择时刻';
    dateTrigger.setAttribute('aria-label', date ? `开奖日期 ${date}` : '选择开奖日期');
    timeTrigger.setAttribute('aria-label', time ? `开奖时刻 ${time}` : '选择开奖时刻');
    dateClear.hidden = !date;
    timeClear.hidden = !time;
    if (input.value === value) return;
    input.value = value;
    input.dispatchEvent(new Event('input', { bubbles: true }));
    input.dispatchEvent(new Event('change', { bubbles: true }));
  }

  function chooseDay(date) {
    selectedDay = date;
    const times = timesOn(date);
    if (selectedTime !== null && !times.has(selectedTime)) {
      selectedTime = [...times].find(value => value >= selectedTime) ?? [...times].at(-1) ?? null;
    }
    syncInputs();
    calendar.hidePopover();
    dateTrigger.focus({ preventScroll: true });
  }

  function renderCalendar(focusDay = selectedDay) {
    const monthEnd = monthStart(month, 1);
    const start = month - mondayOffset(month) * day;
    const gridFocus = focusDay !== null && focusDay >= month && focusDay < monthEnd && focusDay >= firstDay && focusDay <= lastDay
      ? focusDay : Math.max(month, firstDay);
    const heading = new Date(month);
    find('[data-draw-month-label]').textContent = `${heading.getUTCFullYear()} 年 ${heading.getUTCMonth() + 1} 月`;
    previousMonth.disabled = month <= monthStart(firstDay);
    nextMonth.disabled = monthEnd > lastDay;
    const shortcuts = { today, tomorrow: today + day, monday: today + (7 - mondayOffset(today)) * day, week: today + 7 * day, last: lastDay };
    for (const button of dateShortcuts) {
      const date = shortcuts[button.dataset.drawDay];
      button.dataset.value = date;
      button.disabled = date < firstDay || date > lastDay;
      button.setAttribute('aria-pressed', String(date === selectedDay));
    }
    const cells = Array.from({ length: 42 }, (_, index) => {
      const value = start + index * day;
      const button = numberButton(new Date(value).getUTCDate());
      button.dataset.date = value;
      button.dataset.outside = String(value < month || value >= monthEnd);
      button.setAttribute('aria-label', dateText(value));
      button.setAttribute('aria-pressed', String(value === selectedDay));
      if (value === today) button.setAttribute('aria-current', 'date');
      button.disabled = value < firstDay || value > lastDay;
      button.tabIndex = value === gridFocus ? 0 : -1;
      return button;
    });
    days.replaceChildren(...cells);
    find('[data-draw-date-summary]').textContent = selectedDay === null ? '请选择日期' : `已选 ${dateText(selectedDay)}`;
  }

  function openCalendar() {
    updateBounds();
    month = monthStart(selectedDay === null ? firstDay : Math.min(lastDay, Math.max(firstDay, selectedDay)));
    renderCalendar();
  }

  for (const button of dateShortcuts) button.addEventListener('click', () => chooseDay(Number(button.dataset.value)));
  for (const button of [previousMonth, nextMonth]) {
    button.addEventListener('click', () => {
      month = monthStart(month, Number(button.dataset.drawMonth));
      renderCalendar();
      if (button.disabled) days.querySelector('[tabindex="0"]')?.focus({ preventScroll: true });
    });
  }
  find('[data-draw-today]').addEventListener('click', () => {
    month = monthStart(firstDay);
    renderCalendar(firstDay);
    days.querySelector('[tabindex="0"]')?.focus({ preventScroll: true });
  });
  days.addEventListener('click', event => {
    const button = event.target.closest('[data-date]');
    if (button) chooseDay(Number(button.dataset.date));
  });
  days.addEventListener('keydown', event => {
    const steps = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 };
    if (!(event.key in steps) || !event.target.dataset.date) return;
    event.preventDefault();
    const date = Number(event.target.dataset.date) + steps[event.key] * day;
    if (date < firstDay || date > lastDay) return;
    month = monthStart(date);
    renderCalendar(date);
    days.querySelector('[tabindex="0"]').focus({ preventScroll: true });
  });

  function timeButtons(list, count, unit, select) {
    const buttons = Array.from({ length: count }, (_, value) => {
      const button = numberButton(pad(value));
      button.setAttribute('aria-label', `${pad(value)} ${unit}`);
      button.addEventListener('click', () => select(value));
      return button;
    });
    list.replaceChildren(...buttons);
    list.addEventListener('keydown', event => {
      const step = { ArrowUp: -1, ArrowDown: 1 }[event.key];
      if (!step) return;
      event.preventDefault();
      const enabled = buttons.filter(button => !button.disabled);
      const target = enabled[enabled.indexOf(event.target) + step];
      target?.click();
      target?.focus({ preventScroll: true });
    });
    return buttons;
  }

  const hours = timeButtons(find('[data-draw-hours]'), 24, '时', value => {
    const next = value * 60 + pendingTime % 60;
    pendingTime = available.has(next) ? next : [...available].find(time => Math.floor(time / 60) === value);
    renderClock();
  });
  const minutes = timeButtons(find('[data-draw-minutes]'), 60, '分', value => {
    pendingTime = Math.floor(pendingTime / 60) * 60 + value;
    renderClock();
  });

  function updateColumn(buttons, current, isAvailable) {
    for (const [index, button] of buttons.entries()) {
      const selected = index === current;
      button.disabled = !isAvailable(index);
      button.tabIndex = selected ? 0 : -1;
      button.setAttribute('aria-pressed', String(selected));
    }
    const selected = buttons[current];
    if (!selected) return;
    const list = selected.parentElement;
    if (selected.offsetTop < list.scrollTop || selected.offsetTop + selected.offsetHeight > list.scrollTop + list.clientHeight) {
      list.scrollTop = selected.offsetTop - 4;
    }
  }

  function shortcutTime(shortcut) {
    if (shortcut === 'now') return wallTime(earliest);
    if (shortcut === 'hour') return wallTime(earliest + hour);
    const [hours, minutes] = shortcut.split(':').map(Number);
    return pendingDay + hours * hour + minutes * minute;
  }

  function renderClock() {
    const activeHour = Math.floor(pendingTime / 60);
    const availableHours = new Set([...available].map(value => Math.floor(value / 60)));
    updateColumn(hours, activeHour, value => availableHours.has(value));
    updateColumn(minutes, pendingTime % 60, value => available.has(activeHour * 60 + value));
    for (const button of timeShortcuts) {
      const wall = shortcutTime(button.dataset.drawTime);
      const date = dayStart(wall);
      const choices = date === pendingDay ? available : timesOn(date);
      button.disabled = !choices.has((wall - date) / minute);
      button.setAttribute('aria-pressed', String(wall === pendingDay + pendingTime * minute));
    }
    confirm.disabled = !available.has(pendingTime);
    const changedDay = selectedDay !== null && selectedDay !== pendingDay;
    find('[data-draw-time-summary]').textContent = confirm.disabled ? '请选择时刻' :
      `已选 ${changedDay ? `${dateText(pendingDay)} ` : ''}${timeText(pendingTime)}`;
  }

  function openClock() {
    updateBounds();
    pendingDay = Math.min(lastDay, Math.max(firstDay, selectedDay ?? firstDay));
    available = timesOn(pendingDay);
    const preferred = selectedTime ?? 9 * 60;
    const values = [...available];
    pendingTime = values.find(value => value >= preferred) ?? values.at(-1);
    renderClock();
  }

  for (const button of timeShortcuts) {
    button.addEventListener('click', () => {
      const wall = shortcutTime(button.dataset.drawTime);
      pendingDay = dayStart(wall);
      pendingTime = (wall - pendingDay) / minute;
      available = timesOn(pendingDay);
      renderClock();
    });
  }
  confirm.addEventListener('click', () => {
    selectedDay = pendingDay;
    selectedTime = pendingTime;
    syncInputs();
    clock.hidePopover();
    timeTrigger.focus({ preventScroll: true });
  });
  find('[data-draw-cancel]').addEventListener('click', () => {
    clock.hidePopover();
    timeTrigger.focus({ preventScroll: true });
  });

  function connectPanel(trigger, panel, open, focus, width, height) {
    let positioning;
    trigger.addEventListener('click', () => {
      if (panel.matches(':popover-open')) {
        panel.hidePopover();
        return;
      }
      panel.showPopover({ source: trigger });
      positioning = watchPickerPosition(trigger, panel, width, height);
      open();
      focus()?.focus({ preventScroll: true });
    });
    panel.addEventListener('beforetoggle', event => {
      const opening = event.newState === 'open';
      trigger.setAttribute('aria-expanded', String(opening));
      if (!opening) positioning?.abort();
    });
    panel.addEventListener('keydown', event => {
      if (event.key !== 'Escape') return;
      event.preventDefault();
      panel.hidePopover();
      trigger.focus({ preventScroll: true });
    });
    panel.addEventListener('focusout', event => {
      const next = event.relatedTarget;
      if (next && next !== trigger && !panel.contains(next)) panel.hidePopover();
    });
    trigger.addEventListener('keydown', event => {
      if (event.key === 'ArrowDown') {
        event.preventDefault();
        if (!panel.matches(':popover-open')) trigger.click();
      }
    });
  }

  connectPanel(dateTrigger, calendar, openCalendar, () => days.querySelector('[tabindex="0"]'), 402, 402);
  connectPanel(timeTrigger, clock, openClock, () => hours[Math.floor(pendingTime / 60)] ?? timeShortcuts[0], 246, 406);
  dateClear.addEventListener('click', () => {
    selectedDay = null;
    syncInputs();
    dateTrigger.focus({ preventScroll: true });
  });
  timeClear.addEventListener('click', () => {
    selectedTime = null;
    syncInputs();
    timeTrigger.focus({ preventScroll: true });
  });

  syncInputs();
  calendar.hidden = false;
  clock.hidden = false;
  find('.lottery-draw-inputs').hidden = false;
  input.hidden = true;
}
