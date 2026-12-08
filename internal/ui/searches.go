package ui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"strconv"
	"strings"
)

func (m Model) effectiveQuery() string {
	if m.unreadFilter {
		return strings.TrimSpace(m.query + " is:unread")
	}
	return m.query
}
func (m *Model) applySearch(query string) tea.Cmd {
	m.searching = false
	m.spot = spotlightState{}
	m.searchUI.filterFocus = false
	m.search.Blur()
	m.query = query
	m.rememberSearch(query)
	m.unreadFilter = false
	m.search.SetValue(query)
	m.resetPages()
	m.menu = overlay{}
	return m.load()
}

func (m *Model) rememberSearch(query string) {
	if !m.demo && m.recentSearches == nil {
		m.recentSearches = account.RecentSearches(m.email)
	}
	m.recentSearches = account.WithRecentSearch(m.recentSearches, query)
	if !m.demo && strings.TrimSpace(query) != "" {
		if err := account.SaveRecentSearches(m.email, m.recentSearches); err != nil {
			m.setStatus("Could not save search history: "+err.Error(), true)
		}
	}
}

func searchesMenu() menuSpec {
	return menuSpec{
		title:  "Saved searches",
		items:  Model.searchItems,
		choose: func(m *Model, item menuItem) tea.Cmd { return m.chooseSearch(item.id) },
	}
}

// searchPrompt names the search held in the popup's target.
func searchPrompt() menuSpec {
	return menuSpec{title: "Save search", parent: menuSearches, save: (*Model).saveSearch}
}

func (m *Model) saveSearchPrompt() {
	query := m.effectiveQuery()
	if query == "" {
		m.setStatus("Search or filter first, then S saves it", false)
		return
	}
	m.openPrompt(menuEditSearch, query, query)
}

func (m *Model) saveSearch() tea.Cmd {
	name := strings.TrimSpace(m.menu.filter.Value())
	if name == "" {
		m.setStatus("Give this search a name", true)
		return nil
	}
	if m.demo {
		m.openMenu(menuSearches)
		m.setStatus("Search saved", false)
		return nil
	}
	values := account.Searches(m.email)
	found := false
	for i, v := range values {
		if v.Name == name {
			values[i].Query = m.menu.target
			found = true
		}
	}
	if !found {
		values = append(values, account.SavedSearch{Name: name, Query: m.menu.target})
	}
	if err := account.SaveSearches(m.email, values); err != nil {
		m.setStatus(err.Error(), true)
		return nil
	}
	m.openMenu(menuSearches)
	m.setStatus("Search saved", false)
	return nil
}
func (m Model) searchItems() []menuItem {
	if m.demo {
		return nil
	}
	var items []menuItem
	for i, s := range account.Searches(m.email) {
		items = append(items, menuItem{strconv.Itoa(i), "SEARCH", s.Name, s.Query, ""})
	}
	return items
}
func (m *Model) chooseSearch(id string) tea.Cmd {
	if m.demo {
		return nil
	}
	index, err := strconv.Atoi(id)
	values := account.Searches(m.email)
	if err != nil || index < 0 || index >= len(values) {
		return nil
	}
	return m.applySearch(values[index].Query)
}
