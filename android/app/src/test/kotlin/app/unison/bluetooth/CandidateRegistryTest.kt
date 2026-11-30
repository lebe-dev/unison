package app.unison.bluetooth

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Test

class CandidateRegistryTest {
    private var now = 1_000L

    private fun registry(
        capacity: Int = 32,
        ttlMs: Long = 600_000L,
    ): CandidateRegistry<String> = CandidateRegistry(capacity, ttlMs) { now }

    @Test
    fun repeatedFindsKeepTheCandidateId() {
        val registry = registry()
        val first = registry.put("peer", "target")
        val second = registry.put("peer", "target")
        assertEquals(first, second)
        assertEquals("target", registry.find(first))
    }

    @Test
    fun differentPeersGetDifferentIds() {
        val registry = registry()
        val one = registry.put("one", "a")
        val two = registry.put("two", "b")
        assertEquals(setOf("candidate-1", "candidate-2"), setOf(one, two))
    }

    @Test
    fun anExpiredCandidateIsForgotten() {
        val registry = registry(ttlMs = 100)
        val id = registry.put("peer", "target")
        now += 50
        assertNotNull(registry.find(id))
        now += 51
        assertNull(registry.find(id))
        assertNull(registry.idFor("peer"))
    }

    @Test
    fun theOldestCandidateIsEvicted() {
        val registry = registry(capacity = 2)
        val one = registry.put("one", "a")
        registry.put("two", "b")
        registry.put("three", "c")
        assertNull(registry.find(one))
        assertNotNull(registry.find("candidate-2"))
        assertNotNull(registry.find("candidate-3"))
    }

    @Test
    fun clearDropsEveryCandidate() {
        val registry = registry()
        val id = registry.put("peer", "target")
        registry.clear()
        assertNull(registry.find(id))
    }
}
