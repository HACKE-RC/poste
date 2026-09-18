// Exact float64 counterpart of decoding._viterbi; no SIMD/CPU-specific ISA.
#include <cstddef>
#include <cstdint>
#include <limits>
#include <new>
#include <vector>

static_assert(sizeof(double) == 8 && std::numeric_limits<double>::is_iec559,
              "The native decoder requires IEEE 754 float64 doubles");

extern "C" int poste_otp_decoder_abi() noexcept { return 1; }

extern "C" int poste_otp_viterbi(
    const double* scores, const std::uint8_t* endpoints,
    std::size_t size, std::uint8_t* path) noexcept {
    if (size == 0) return 0;
    if (!scores || !endpoints || !path ||
        size > std::numeric_limits<std::size_t>::max() / 5) return 1;
    try {
        constexpr std::uint8_t O = 0, B = 1, I = 2, L = 3, U = 4;
        const double negative_infinity = -std::numeric_limits<double>::infinity();
        std::vector<std::uint8_t> closed_predecessor(size), open_predecessor(size);
        double old_o = 0.0, old_b = negative_infinity, old_i = negative_infinity;
        double old_l = negative_infinity, old_u = negative_infinity;
        for (std::size_t position = 0; position < size; ++position) {
            double best_closed = old_o;
            std::uint8_t closed_tag = O;
            // Strict comparisons preserve Python's O, L, U tie priority.
            if (old_l > best_closed) { best_closed = old_l; closed_tag = L; }
            if (old_u > best_closed) { best_closed = old_u; closed_tag = U; }
            const bool choose_b = old_b >= old_i;
            const double best_open = choose_b ? old_b : old_i;
            closed_predecessor[position] = closed_tag;
            open_predecessor[position] = choose_b ? B : I;
            const double* row = scores + position * 5;
            old_o = best_closed + row[O];
            old_b = endpoints[position] ? best_closed + row[B] : negative_infinity;
            old_i = best_open + row[I];
            old_l = endpoints[position + 1] ? best_open + row[L] : negative_infinity;
            old_u = endpoints[position] && endpoints[position + 1]
                ? best_closed + row[U] : negative_infinity;
        }
        double best_final = old_o;
        std::uint8_t state = O;
        if (old_l > best_final) { best_final = old_l; state = L; }
        if (old_u > best_final) { state = U; }
        for (std::size_t position = size; position-- > 0;) {
            path[position] = state;
            state = (state == I || state == L)
                ? open_predecessor[position] : closed_predecessor[position];
        }
        return 0;
    } catch (const std::bad_alloc&) {
        return 2;
    } catch (...) {
        return 3;
    }
}
