/**
 * Excerpts copied verbatim from knowledge/docs/*.md in this repository, so the
 * demo agent's `search_knowledge` step returns the same guidance the real
 * retrieval index holds. The demo does not run the hybrid retriever itself.
 */
export interface Chunk {
  id: string
  doc: string
  text: string
}

export const RUNBOOKS: Record<string, Chunk[]> = {
  motor_overheat: [
    { id: 'kb:runbook-motor-overheat#1', doc: 'Runbook: Motor overheating', text: 'Vehicle idle: propose `return_to_depot`. The vehicle must cool before returning to service.' },
    { id: 'kb:runbook-motor-overheat#2', doc: 'Runbook: Motor overheating', text: 'Vehicle on a trip: do not cancel. Let the trip finish at reduced speed, then pull the vehicle at drop-off.' },
  ],
  battery_degradation: [
    { id: 'kb:runbook-battery-degradation#1', doc: 'Runbook: Battery degradation and abnormal drain', text: 'Drain that is 6x or more the model, sudden onset, and also present while parked, indicates a hardware fault such as a shorted cell, a stuck contactor or a parasitic load. Remove the vehicle from service immediately.' },
    { id: 'kb:runbook-battery-degradation#2', doc: 'Runbook: Battery degradation and abnormal drain', text: 'Drain 2x to 3x the model, sustained across several windows, indicates cell imbalance or a failing module. Schedule the vehicle for inspection.' },
    { id: 'kb:runbook-battery-degradation#3', doc: 'Runbook: Battery degradation and abnormal drain', text: 'A fleet-wide shift in drain with no single outlier is environmental, not a vehicle fault.' },
  ],
  comm_failure: [
    { id: 'kb:runbook-comm-failure#1', doc: 'Runbook: Vehicle communication failure', text: 'One vehicle silent, the rest of the fleet healthy: a vehicle-side fault (modem, power, or tunnel and dead zone).' },
    { id: 'kb:runbook-comm-failure#2', doc: 'Runbook: Vehicle communication failure', text: 'Many vehicles silent at once, especially all vehicles on one Kafka partition: a platform fault. Check consumer lag on the dashboard and processor health first.' },
    { id: 'kb:runbook-comm-failure#3', doc: 'Runbook: Vehicle communication failure', text: 'If the last status was `on_trip`, treat as critical: a passenger is in a vehicle that cannot be reached.' },
  ],
}
