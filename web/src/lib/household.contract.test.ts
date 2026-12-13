// Type-level contract for the household surfaces, checked by svelte-check in
// `bun --cwd=web run check:api`. Every cross-surface read (requests list,
// request detail, symptoms, recovery, module state) resolves through the
// same generated document, so the same rows cannot drift per surface.
import type { components } from './api.gen';
import { expect, test } from 'vitest';
import type {
	cancelRequest,
	chooseHouseholdRecovery,
	createRequest,
	decideRequest,
	enableHouseholdModule,
	getHouseholdModule,
	getHouseholdRecovery,
	getRequest,
	getRequestPolicy,
	joinRequest,
	listRequests,
	listSymptoms,
	reopenSymptom,
	reportSymptom,
	resolveSymptom,
	stopHouseholdModule,
	HouseholdModuleState,
	RecoveryScope,
	Request,
	RequestBody,
	RequestPage,
	SymptomBody
} from './api';

type Equals<A, B> =
	(<T>() => T extends A ? 1 : 2) extends <T>() => T extends B ? 1 : 2 ? true : false;
type Schemas = components['schemas'];

// The list, the detail, and every mutation answer with the one generated
// Request row: no surface invents its own projection of the same request.
export const householdContract: [
	Equals<Awaited<ReturnType<typeof createRequest>>, Schemas['Request']>,
	Equals<Awaited<ReturnType<typeof joinRequest>>, Schemas['Request']>,
	Equals<Awaited<ReturnType<typeof listRequests>>, Schemas['RequestPage']>,
	Equals<Awaited<ReturnType<typeof getRequest>>, Schemas['Request']>,
	Equals<Awaited<ReturnType<typeof decideRequest>>, Schemas['Request']>,
	Equals<Awaited<ReturnType<typeof cancelRequest>>, Schemas['Request']>,
	Equals<Request, Schemas['Request']>,
	Equals<RequestPage['items'], Schemas['Request'][]>,
	Equals<Parameters<typeof createRequest>[0], Schemas['RequestBody']>,
	Equals<Parameters<typeof decideRequest>[1], Schemas['DecisionBody']>,
	Equals<
		Request['status'],
		'requested' | 'awaiting_approval' | 'approved' | 'denied' | 'cancelled'
	>,
	Equals<
		Request['fulfillment'],
		| 'requested'
		| 'awaiting_approval'
		| 'approved'
		| 'denied'
		| 'cancelled'
		| 'available'
		| undefined
	>,
	Equals<
		Request['notification'],
		'pending' | 'uncertain' | 'exhausted' | 'withheld' | 'delivered' | undefined
	>,
	Equals<RequestBody['kind'], 'movie' | 'series'>,
	// Symptoms keep one generated row across report, list, resolve, reopen.
	Equals<Awaited<ReturnType<typeof reportSymptom>>, Schemas['Symptom']>,
	Equals<Awaited<ReturnType<typeof listSymptoms>>, Schemas['Symptom'][]>,
	Equals<Awaited<ReturnType<typeof resolveSymptom>>, Schemas['Symptom']>,
	Equals<Awaited<ReturnType<typeof reopenSymptom>>, Schemas['Symptom']>,
	Equals<SymptomBody['requestId'], number | undefined>,
	Equals<Parameters<typeof resolveSymptom>[1], Schemas['SymptomTransitionBody']>,
	// Recovery and the module lifecycle resolve through the same document.
	Equals<Awaited<ReturnType<typeof getHouseholdRecovery>>, Schemas['RecoveryScope']>,
	Equals<Awaited<ReturnType<typeof chooseHouseholdRecovery>>, Schemas['RecoveryScope']>,
	Equals<RecoveryScope['mode'], 'current' | 'historical'>,
	Equals<RecoveryScope['checked'], Schemas['RecoveryItem'][]>,
	Equals<Parameters<typeof chooseHouseholdRecovery>[0], Schemas['RecoveryChoiceBody']>,
	Equals<Awaited<ReturnType<typeof getHouseholdModule>>, Schemas['HouseholdModuleState']>,
	Equals<Awaited<ReturnType<typeof stopHouseholdModule>>, Schemas['HouseholdModuleState']>,
	Equals<Awaited<ReturnType<typeof enableHouseholdModule>>, Schemas['HouseholdModuleState']>,
	Equals<HouseholdModuleState['state'], 'enabled' | 'stopping' | 'disabled'>,
	Equals<Awaited<ReturnType<typeof getRequestPolicy>>, Schemas['RequestLimitPolicy']>
] = [
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true,
	true
];

// The type tuple above is the contract; this only keeps the host test
// project from reporting an empty suite for a type-level file.
test('household contract tuple holds', () => {
	expect(householdContract.every((cell) => cell === true)).toBe(true);
});
