export default function OverviewPage() {
  return (
    <section>
      <div className="pageHeader">
        <div>
          <h1 className="pageTitle">Overview</h1>
          <p className="pageSubtitle">
            Gateway traffic health, latency percentiles, and monthly budget spend.
          </p>
        </div>
      </div>
      <div className="card">
        <div className="cardBody">
          <p style={{ margin: 0, color: "var(--text-secondary)" }}>
            Authenticated session active. Overview metrics land in the next slice.
          </p>
        </div>
      </div>
    </section>
  );
}
