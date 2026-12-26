// The time zone form on the calendar. The server draws every time; this only
// posts the form, when the visitor picks another zone and once on the first
// visit, when the browser's own zone is not the one the page is shown in.
(function () {
  var form = document.getElementById('zone-form');
  if (!form) return;
  var select = document.getElementById('zone');

  select.addEventListener('change', function () { form.submit(); });

  if (!form.hasAttribute('data-detect')) return;
  var zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  if (!zone || zone === select.value) return;
  select.value = zone;
  if (select.value !== zone) select.add(new Option(zone, zone, true, true));
  form.submit();
})();
