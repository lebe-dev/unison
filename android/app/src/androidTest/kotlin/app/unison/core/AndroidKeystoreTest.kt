package app.unison.core

import androidx.test.ext.junit.runners.AndroidJUnit4
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertThrows
import org.junit.Test
import org.junit.runner.RunWith
import java.security.GeneralSecurityException

@RunWith(AndroidJUnit4::class)
class AndroidKeystoreTest {
    @Test
    fun secretSurvivesWrapAndUnwrap() {
        val plain = "a secret of the core".toByteArray()

        val wrapped = AndroidKeystore.wrap(plain)

        assertFalse(wrapped.contentEquals(plain))
        assertArrayEquals(plain, AndroidKeystore.unwrap(wrapped))
        assertArrayEquals(ByteArray(0), AndroidKeystore.unwrap(AndroidKeystore.wrap(ByteArray(0))))
    }

    @Test
    fun everyWrapUsesAFreshIv() {
        val plain = "the same secret".toByteArray()

        val first = AndroidKeystore.wrap(plain)
        val second = AndroidKeystore.wrap(plain)

        assertFalse(first.contentEquals(second))
        assertArrayEquals(plain, AndroidKeystore.unwrap(first))
        assertArrayEquals(plain, AndroidKeystore.unwrap(second))
    }

    @Test
    fun tamperedCiphertextIsRefused() {
        val wrapped = AndroidKeystore.wrap("tamper me".toByteArray())
        val tampered = wrapped.copyOf()
        tampered[tampered.lastIndex] = (tampered[tampered.lastIndex].toInt() xor 1).toByte()

        assertThrows(GeneralSecurityException::class.java) { AndroidKeystore.unwrap(tampered) }
        val tamperedIv = tampered.copyOf().also { it[1] = (it[1].toInt() xor 1).toByte() }
        assertThrows(GeneralSecurityException::class.java) { AndroidKeystore.unwrap(tamperedIv) }
    }

    @Test
    fun shortOrUnknownBlobIsRefused() {
        val wrapped = AndroidKeystore.wrap("versioned".toByteArray())

        assertThrows(IllegalArgumentException::class.java) { AndroidKeystore.unwrap(ByteArray(13)) }
        assertThrows(IllegalArgumentException::class.java) {
            AndroidKeystore.unwrap(wrapped.copyOf().also { it[0] = 2.toByte() })
        }
    }
}
