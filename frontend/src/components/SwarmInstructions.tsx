import '../styles/features/swarm-instructions.css';
import { useId, useState } from 'preact/hooks';
import { Icon } from './Icon';

export function SwarmInstructions() {
  const swarmId = useId();
  const [swarmOpen, setSwarmOpen] = useState(false);
  return (
    <>
      <button
        class="swarm-instructions-toggle"
        type="button"
        aria-expanded={swarmOpen}
        aria-controls={swarmId}
        onClick={() => setSwarmOpen(!swarmOpen)}
      >
        <svg width="16" height="16" viewBox="0 0 24 24" aria-hidden="true">
          <circle cx="12" cy="5" r="3" />
          <circle cx="5" cy="18.5" r="3" />
          <circle cx="19" cy="18.5" r="3" />
          <path d="M12 8v3.5m-7 4v-2a2 2 0 0 1 2-2h10a2 2 0 0 1 2 2v2" />
        </svg>
        Swarm instructions added
        <Icon name="chevron-down" />
      </button>
      <div class="swarm-instructions-panel" id={swarmId} hidden={!swarmOpen} dir="ltr">
        <div class="swarm-instructions-card">
          <div class="swarm-instructions-heading">
            <h3>What the coordinator received</h3>
            <span>This turn only</span>
          </div>
          <div class="swarm-instructions-body">
            <p>
              The <code>swarm.run</code> guide and instructions to split the work, launch the
              workers, verify their results, and give you one answer.
            </p>
            <p>
              <strong>Defaults:</strong> 10 workers on the current model in one wave. Your request
              overrides these defaults.
            </p>
          </div>
        </div>
      </div>
    </>
  );
}
