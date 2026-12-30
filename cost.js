// List prices per month in US dollars, checked on 30 December 2026. WHMCS: prices from 1 January 2027.
const tier = (n, tiers) => tiers.find(([max]) => n <= max)[1];
const cost = {
  cpanel: n => n > 100 ? 76.99 + (n - 100) * 0.55 : tier(n, [[1, 32.99], [5, 38.99], [30, 58.99], [100, 76.99]]),
  directadmin: n => tier(n, [[2, 5], [10, 15], [Infinity, 29]]),
  whmcs: n => tier(n, [[250, 39.99], [500, 62.99], [1000, 99.99]]),
};
if (typeof document !== "undefined") {
  const $ = id => document.getElementById(id);
  const steps = [1, 5, 10, 30, 50, 100, 150, 200, 250, 300, 400, 500, 750, 1000];
  const usd = v => "$" + v.toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 });
  const draw = () => {
    const n = steps[$("n").value], c = cost.cpanel(n), d = cost.directadmin(n), w = cost.whmcs(n);
    $("n").setAttribute("aria-valuetext", n + " accounts");
    $("count").textContent = n.toLocaleString("en-US");
    $("c1").textContent = usd(c); $("d1").textContent = usd(d);
    $("w1").textContent = $("w2").textContent = usd(w);
    $("ct").textContent = usd(c + w); $("dt").textContent = usd(d + w);
    $("year").textContent = `Over a year that is ${usd((c + w) * 12)} with cPanel or ${usd((d + w) * 12)} with DirectAdmin.`;
  };
  $("n").max = steps.length - 1;
  $("n").addEventListener("input", draw);
  draw();
} else {
  const eq = (a, b) => { if (Math.abs(a - b) > 1e-9) throw new Error(a + " != " + b); };
  eq(cost.cpanel(1), 32.99); eq(cost.cpanel(30), 58.99); eq(cost.cpanel(100), 76.99); eq(cost.cpanel(200), 131.99);
  eq(cost.directadmin(2), 5); eq(cost.directadmin(11), 29); eq(cost.whmcs(250), 39.99); eq(cost.whmcs(1000), 99.99);
  console.log("ok");
}
