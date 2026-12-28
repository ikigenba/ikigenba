// The time zone form on the calendar. The server draws every time; this only
// posts the form, when the visitor picks another zone and once on the first
// visit, when the browser's own zone is not the one the page is shown in, and
// puts the focus back on the list a zone was picked from. The calendar with
// every time taken has no list: there the form holds the zone in a hidden
// field, and only the first visit's post happens.
(function () {
  var form = document.getElementById('zone-form');
  if (!form) return;
  var select = document.getElementById('zone');
  var shown = select.value;

  function post() {
    if (select.value === shown) return;
    try { sessionStorage.setItem('zone-picked', select.value); } catch (e) { /* storage is blocked */ }
    form.submit();
  }

  // A choice from the open list is final and is posted at once. A key pressed
  // on the closed list changes the choice at every press, so then it is posted
  // on Enter or on leaving. On a Mac the up and down keys open the list.
  var stepping = false;
  var opens = [' ', 'F4'];
  if (/^(Mac|iP)/.test(navigator.platform)) opens.push('ArrowUp', 'ArrowDown');
  select.addEventListener('pointerdown', function () { stepping = false; });
  select.addEventListener('keydown', function (e) {
    if (e.key === 'Enter') {
      e.preventDefault();
      post();
      return;
    }
    stepping = !e.altKey && opens.indexOf(e.key) < 0;
  });
  select.addEventListener('change', function () { if (!stepping) post(); });
  select.addEventListener('blur', function () {
    // It is still the active element when only the window lost the focus.
    if (document.activeElement !== select) post();
  });

  // The calendar a choice led to takes the focus back to where it was made. One
  // in another zone is not that calendar: the visitor went elsewhere first.
  try {
    var picked = sessionStorage.getItem('zone-picked');
    sessionStorage.removeItem('zone-picked');
    if (picked === shown) select.focus();
  } catch (e) { /* storage is blocked */ }

  if (!form.hasAttribute('data-detect')) return;
  var zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  if (!zone || zone === select.value) return;
  select.value = zone;
  if (select.value !== zone) select.add(new Option(zone, zone, true, true));
  form.submit();
})();
